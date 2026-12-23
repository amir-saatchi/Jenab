package webcheck

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The view runtime builds on this package (R-48), so it imports nothing
// that opens connections. Of what has to do with networks, these don't;
// httpguts and net/textproto, say, import net.
func TestNoSockets(t *testing.T) {
	safe := []string{"net/netip", "net/url", "golang.org/x/net/html", "golang.org/x/net/idna", "github.com/andybalholm/cascadia"}
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	for _, n := range files {
		if strings.HasSuffix(n, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), n, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, im := range f.Imports {
			p, _ := strconv.Unquote(im.Path.Value)
			if (strings.Contains(p, ".") || p == "net" || strings.HasPrefix(p, "net/") || strings.HasPrefix(p, "crypto/")) && !slices.Contains(safe, p) {
				t.Errorf("%s imports %s; check with go list -deps that it does not import net", n, p)
			}
		}
	}
}
