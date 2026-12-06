package mcpserver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Who can reach the app. Another local user can't be made here (no
// system changes), so it is stood in for by this user's token with the
// user's SID turned deny-only (CreateRestrictedToken): to an access check
// that is another account in the same groups (Users, Authenticated
// Users, INTERACTIVE, Everyone). A sandboxed process of this user is
// stood in for by the token at low integrity.

var (
	modadvapi32               = windows.NewLazySystemDLL("advapi32.dll")
	procCreateRestrictedToken = modadvapi32.NewProc("CreateRestrictedToken")
)

const disableMaxPrivilege = 0x1

// asOther runs fn on this thread as the stand-in for another user (other)
// or for a low-integrity process (low).
func asToken(t *testing.T, kind string, fn func()) {
	t.Helper()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY|windows.TOKEN_IMPERSONATE|windows.TOKEN_ASSIGN_PRIMARY|windows.TOKEN_ADJUST_DEFAULT, &tok); err != nil {
		t.Fatal(err)
	}
	defer tok.Close()
	src := tok
	if kind == "other" {
		u, err := tok.GetTokenUser()
		if err != nil {
			t.Fatal(err)
		}
		dis := windows.SIDAndAttributes{Sid: u.User.Sid}
		var rt windows.Token
		r, _, err := procCreateRestrictedToken.Call(uintptr(tok), disableMaxPrivilege, 1, uintptr(unsafe.Pointer(&dis)), 0, 0, 0, 0, uintptr(unsafe.Pointer(&rt)))
		if r == 0 {
			t.Fatal("CreateRestrictedToken:", err)
		}
		defer rt.Close()
		src = rt
	}
	var imp windows.Token
	if err := windows.DuplicateTokenEx(src, windows.MAXIMUM_ALLOWED, nil, windows.SecurityImpersonation, windows.TokenImpersonation, &imp); err != nil {
		t.Fatal(err)
	}
	defer imp.Close()
	if kind == "low" {
		low, err := windows.CreateWellKnownSid(windows.WinLowLabelSid)
		if err != nil {
			t.Fatal(err)
		}
		tml := windows.Tokenmandatorylabel{Label: windows.SIDAndAttributes{Sid: low, Attributes: windows.SE_GROUP_INTEGRITY}}
		if err := windows.SetTokenInformation(imp, windows.TokenIntegrityLevel, (*byte)(unsafe.Pointer(&tml)), tml.Size()); err != nil {
			t.Fatal(err)
		}
	}
	if err := windows.SetThreadToken(nil, imp); err != nil {
		t.Fatal(err)
	}
	defer windows.SetThreadToken(nil, 0)
	fn()
}

// The pipe's DACL holds only the user; another user and a low-integrity
// process can't open it; a pipe with the default security would let the
// other user read; the name can't be taken first; remote clients are
// rejected.
func TestPipeSecurity(t *testing.T) {
	e := newEnv(t)
	d, _ := serveApp(t, e, "pipe")
	name, _ := PipeName(e.root)
	c, err := d.Dial(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.GetSecurityInfo(c.(*pipeConn).h, windows.SE_KERNEL_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.OWNER_SECURITY_INFORMATION|windows.LABEL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	sid, _ := UserSID()
	got := strings.ReplaceAll(sd.String(), sid, "<user>")
	t.Logf("pipe security: %s", got)
	if !strings.Contains(got, "D:P(A;;FA;;;<user>)") || strings.Count(got, "(A;") != 1 {
		t.Errorf("the DACL isn't the user's alone: %s", got)
	}
	if !strings.Contains(got, "(ML;;NRNW;;;ME)") && !strings.Contains(got, "(ML;;NWNR;;;ME)") {
		t.Errorf("the label isn't medium, no-read-up and no-write-up: %s", got)
	}

	open := func(path string, access uint32) error {
		p, _ := windows.UTF16PtrFromString(path)
		h, err := windows.CreateFile(p, access, 0, nil, windows.OPEN_EXISTING, windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
		if err == nil {
			windows.CloseHandle(h)
		}
		return err
	}
	// Neither another user nor a low-integrity process of this user may
	// open it, for reading and writing or for reading alone (a read-only
	// open would hold an instance and a slot).
	for _, kind := range []string{"other", "low"} {
		for _, a := range []struct {
			name   string
			access uint32
		}{{"read and write", windows.GENERIC_READ | windows.GENERIC_WRITE}, {"read only", windows.GENERIC_READ}} {
			var err error
			asToken(t, kind, func() { err = open(name, a.access) })
			t.Logf("%s user opens the pipe, %s: %v", kind, a.name, err)
			if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
				t.Errorf("%s, %s: %v, want access denied", kind, a.name, err)
			}
		}
	}

	// The first pass's label, no-write-up alone, for comparison: a
	// low-integrity process could open it for reading.
	sid2, _ := UserSID()
	nwsd, err := windows.SecurityDescriptorFromString("O:" + sid2 + "D:P(A;;GA;;;" + sid2 + ")S:(ML;;NW;;;ME)")
	if err != nil {
		t.Fatal(err)
	}
	nwn, _ := windows.UTF16PtrFromString(name + "-nw")
	nwh, err := windows.CreateNamedPipe(nwn, windows.PIPE_ACCESS_DUPLEX, windows.PIPE_TYPE_BYTE|windows.PIPE_WAIT, 1, 512, 512, 0,
		&windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: nwsd})
	if err != nil {
		t.Fatal(err)
	}
	var nwerr error
	asToken(t, "low", func() { nwerr = open(name+"-nw", windows.GENERIC_READ) })
	windows.CloseHandle(nwh)
	t.Logf("low user opens a pipe labelled no-write-up alone, read only: %v", nwerr)

	// The default security, for comparison: Everyone may read.
	dn, _ := windows.UTF16PtrFromString(name + "-default")
	h, err := windows.CreateNamedPipe(dn, windows.PIPE_ACCESS_DUPLEX, windows.PIPE_TYPE_BYTE|windows.PIPE_WAIT, 1, 512, 512, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	var derr error
	asToken(t, "other", func() { derr = open(name+"-default", windows.GENERIC_READ) })
	t.Logf("other user opens a pipe with the default security, for reading: %v", derr)
	// The same pipe has no PIPE_REJECT_REMOTE_CLIENTS: through SMB?
	rdef := open(`\\127.0.0.1\pipe\`+strings.TrimPrefix(name, `\\.\pipe\`)+"-default", windows.GENERIC_READ|windows.GENERIC_WRITE)
	t.Logf("open the default pipe (no reject-remote flag) through \\\\127.0.0.1: %v", rdef)
	windows.CloseHandle(h)

	// Taken first: a second listener on the name fails.
	if l, err := ListenPipe(e.root); err == nil {
		l.Close()
		t.Error("a second listener took the pipe's name")
	} else {
		t.Logf("second listener: %v", err)
	}

	// Remote: the same pipe through SMB on loopback counts as remote.
	remote := `\\127.0.0.1\pipe\` + strings.TrimPrefix(name, `\\.\pipe\`)
	rerr := open(remote, windows.GENERIC_READ|windows.GENERIC_WRITE)
	t.Logf("open through \\\\127.0.0.1 (SMB, remote): %v", rerr)
	if rerr == nil {
		t.Error("a remote client opened the pipe")
	}
}

// The TCP token file: another user can't read it; a low-integrity process
// of the user can, as files in the profile are readable up (no
// no-read-up label): a sandboxed process could then call the app. The
// port itself takes any local connection, so the token is the only check.
func TestTCPTokenFile(t *testing.T) {
	e := newEnv(t)
	serveApp(t, e, "tcp")
	file := filepath.Join(e.root, TCPFile)
	for _, kind := range []string{"other", "low"} {
		var err error
		asToken(t, kind, func() { _, err = os.ReadFile(file) })
		t.Logf("%s reads %s: %v", kind, TCPFile, err)
		if kind == "other" && err == nil {
			t.Error("another user read the token file")
		}
	}
	// What a build could do: label the file no-read-up.
	sd, err := windows.SecurityDescriptorFromString("S:(ML;;NRNWNX;;;ME)")
	if err != nil {
		t.Fatal(err)
	}
	sacl, _, err := sd.SACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(file, windows.SE_FILE_OBJECT, windows.LABEL_SECURITY_INFORMATION, nil, nil, nil, sacl); err != nil {
		t.Fatal(err)
	}
	var err2 error
	asToken(t, "low", func() { _, err2 = os.ReadFile(file) })
	t.Logf("low reads the token file labelled no-read-up: %v", err2)
	if err2 == nil {
		t.Error("the no-read-up label didn't stop a low-integrity read")
	}
}
