package workspace

import (
	"bytes"
	"encoding/binary"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

// File is a text file's content, decoded to UTF-8.
type File struct {
	Path string // as the folder names it
	Size int64  // in bytes, on disk
	Text string
	// Cut: the file is larger than the most that was read, so Text stops
	// before its end.
	Cut bool
}

// ReadFile reads the text file at p, at most max bytes of it. A folder,
// a binary file, a hard-linked file and every path Resolve refuses are
// *Errors.
func (r *Root) ReadFile(p string, max int64) (File, error) {
	e, err := r.Resolve(p)
	if err != nil {
		return File{}, err
	}
	if e.Dir {
		return File{}, errorf(p, NotFile, "%s is a folder: use list_files for what is in it", p)
	}
	data, size, err := r.readAt(p, e.Path, max)
	if err != nil {
		return File{}, err
	}
	text, ok := decode(data)
	if !ok {
		return File{}, errorf(p, Binary, "%s is a binary file, not text, so it isn't read", p)
	}
	return File{Path: e.Path, Size: size, Text: text, Cut: size > int64(len(data))}, nil
}

// readAt reads at most max bytes of rel, a path Resolve gave, through
// opened; given is the path as the agent wrote it.
func (r *Root) readAt(given, rel string, max int64) ([]byte, int64, error) {
	f, fi, err := r.opened(given, rel)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, max))
	return data, fi.Size(), err
}

// opened opens rel, a path Resolve gave or a walk found, through the
// os.Root, and checks what it opened: a plain file, with one name, that
// is at rel now. A file swapped for a link after rel was checked fails
// the last check, and a hard link, which may be a blocked file or one
// outside the folder under another name, the second.
func (r *Root) opened(given, rel string) (*os.File, fs.FileInfo, error) {
	f, err := r.root.Open(rel)
	if err != nil {
		return nil, nil, err
	}
	fi, err := f.Stat()
	if err == nil {
		err = r.check(f, fi, given, rel)
	}
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, fi, nil
}

func (r *Root) check(f *os.File, fi fs.FileInfo, given, rel string) error {
	if !fi.Mode().IsRegular() {
		return errorf(given, NotFile, "%s is not a plain file", given)
	}
	switch n, err := links(f); {
	case err != nil:
		return errorf(given, HardLinked, "%s: whether it has other names (hard links) couldn't be checked, so it isn't read", given)
	case n > 1:
		return hardLinked(given)
	}
	if !r.at(f, fi, rel) {
		return errorf(given, Link, "%s changed while it was opened, so it isn't read", given)
	}
	return nil
}

func hardLinked(given string) *Error {
	return errorf(given, HardLinked, "%s is a hard-linked file: it has another name, which may be outside the linked folder or blocked, so it isn't read", given)
}

// at reports whether the open file f, with info fi, is rel in the folder
// now: by the path the system has for it, or where that can't be told,
// by each folder on the way being a folder, not a link, and rel being the
// same file.
func (r *Root) at(f *os.File, fi fs.FileInfo, rel string) bool {
	if r.final != "" {
		if p, err := finalPath(f); err == nil {
			got, ok := r.inside(p)
			return ok && (got == rel || r.fold && strings.EqualFold(got, rel))
		}
	}
	parts := strings.Split(rel, "/")
	for i := range parts {
		x, err := r.root.Lstat(strings.Join(parts[:i+1], "/"))
		switch {
		case err != nil:
			return false
		case i < len(parts)-1 && !x.IsDir():
			return false
		case i == len(parts)-1 && !os.SameFile(x, fi):
			return false
		}
	}
	return true
}

// inside is the system path p relative to the folder's final path, as a
// slash path; ok is false when p isn't below it.
func (r *Root) inside(p string) (string, bool) {
	top := r.final
	if len(p) <= len(top) {
		return "", false
	}
	if head := p[:len(top)]; head != top && !(r.fold && strings.EqualFold(head, top)) {
		return "", false
	}
	rest := p[len(top):]
	if !os.IsPathSeparator(top[len(top)-1]) {
		if !os.IsPathSeparator(rest[0]) {
			return "", false
		}
		rest = rest[1:]
	}
	return filepath.ToSlash(rest), true
}

// decode makes data text: a UTF-8 byte order mark is dropped, UTF-16 with
// its mark is decoded, and bytes that aren't UTF-8 become U+FFFD. ok is
// false for binary data: a NUL anywhere in it, or for UTF-16 a NUL or a
// lone surrogate.
func decode(data []byte) (string, bool) {
	switch {
	case bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}):
		data = data[3:]
	case bytes.HasPrefix(data, []byte{0xFF, 0xFE}):
		return utf16Text(data[2:], binary.LittleEndian)
	case bytes.HasPrefix(data, []byte{0xFE, 0xFF}):
		return utf16Text(data[2:], binary.BigEndian)
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return "", false
	}
	return strings.ToValidUTF8(string(data), "\uFFFD"), true
}

// utf16Text decodes UTF-16; a pair cut at the end, as a read that stops
// at its most bytes leaves it, is dropped.
func utf16Text(data []byte, order binary.ByteOrder) (string, bool) {
	us := make([]uint16, len(data)/2)
	for i := range us {
		us[i] = order.Uint16(data[2*i:])
	}
	for i := 0; i < len(us); i++ {
		switch u := us[i]; {
		case u == 0:
			return "", false
		case utf16.IsSurrogate(rune(u)) && u < 0xDC00:
			if i+1 == len(us) {
				us = us[:i]
				break
			}
			if next := us[i+1]; next < 0xDC00 || next > 0xDFFF {
				return "", false
			}
			i++
		case utf16.IsSurrogate(rune(u)):
			return "", false
		}
	}
	return string(utf16.Decode(us)), true
}

// Lines splits text into lines without their line breaks (\n or \r\n). A
// break at the end starts no line.
func Lines(text string) []string {
	if text == "" {
		return nil
	}
	ls := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	for i, l := range ls {
		ls[i] = strings.TrimSuffix(l, "\r")
	}
	return ls
}
