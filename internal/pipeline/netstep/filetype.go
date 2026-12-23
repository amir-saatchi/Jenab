package netstep

import (
	"bytes"
	"encoding/binary"
	"errors"
	"strings"
	"unicode/utf16"
)

// markupHead is how much of a text file is read to find its first
// element.
const markupHead = 64 << 10

const unknownMIME = "application/octet-stream"

// isText reports whether the type mt is one that the text of a web page or
// an SVG can pass as.
func isText(mt string) bool {
	return strings.HasPrefix(mt, "text/") || strings.HasPrefix(mt, "application/json")
}

// markupType finds a web page or an SVG in head, the start of a file whose
// first bytes look like plain text or XML: a byte-order mark, UTF-16, a
// long comment or a doctype before the first element hides them from the
// usual detection. It gives text/html, image/svg+xml, or "" for anything
// else. A file whose first element or word isn't in head, after a long
// comment or a lot of space, is of an unknown type.
func markupType(head []byte, whole bool) string {
	b := utf8Text(head)
	for {
		b = bytes.TrimLeft(b, " \t\r\n\f\x00")
		end := ""
		switch {
		case bytes.HasPrefix(b, []byte("<!--")):
			end = "-->"
		case bytes.HasPrefix(b, []byte("<?")):
			end = "?>"
		case len(b) >= 9 && strings.EqualFold(string(b[:9]), "<!doctype"):
			name := strings.ToLower(string(bytes.TrimLeft(b[9:min(len(b), 64)], " \t\r\n\f")))
			switch {
			case strings.HasPrefix(name, "html"):
				return "text/html"
			case strings.HasPrefix(name, "svg"):
				return "image/svg+xml"
			}
			end = ">"
			// The doctype's own declarations are between [ and ].
			if i, j := bytes.IndexByte(b, '['), bytes.IndexByte(b, '>'); i >= 0 && (j < 0 || i < j) {
				end = "]"
			}
		default:
			if len(b) == 0 && !whole {
				return unknownMIME
			}
			return elementType(b)
		}
		i := bytes.Index(b, []byte(end))
		if i < 0 {
			if whole {
				return ""
			}
			return unknownMIME
		}
		b = b[i+len(end):]
		if end == "]" {
			b = bytes.TrimPrefix(bytes.TrimLeft(b, " \t\r\n"), []byte(">"))
		}
	}
}

// htmlStarts are elements a web page can start with that aren't usual
// names in an XML file.
var htmlStarts = map[string]bool{"html": true, "head": true, "body": true, "script": true, "iframe": true, "meta": true, "style": true}

// elementType is the type of a file that starts with the element b, with
// any namespace prefix.
func elementType(b []byte) string {
	if len(b) == 0 || b[0] != '<' {
		return ""
	}
	name := b[1:min(len(b), 128)]
	if i := bytes.IndexAny(name, " \t\r\n\f/>"); i >= 0 {
		name = name[:i]
	}
	if i := bytes.LastIndexByte(name, ':'); i >= 0 {
		name = name[i+1:]
	}
	switch n := strings.ToLower(string(name)); {
	case n == "svg":
		return "image/svg+xml"
	case htmlStarts[n]:
		return "text/html"
	}
	return ""
}

// utf8Text is b without its byte-order mark, as UTF-8.
func utf8Text(b []byte) []byte {
	var order binary.ByteOrder
	switch {
	case bytes.HasPrefix(b, []byte("\xef\xbb\xbf")):
		return b[3:]
	case bytes.HasPrefix(b, []byte("\xff\xfe")):
		order = binary.LittleEndian
	case bytes.HasPrefix(b, []byte("\xfe\xff")):
		order = binary.BigEndian
	default:
		return b
	}
	u := make([]uint16, 0, len(b)/2)
	for b = b[2:]; len(b) >= 2; b = b[2:] {
		u = append(u, order.Uint16(b))
	}
	return []byte(string(utf16.Decode(u)))
}

// isUTF16 reports whether head has the byte-order mark of UTF-16, whose
// text holds zero bytes.
func isUTF16(head []byte) bool {
	return bytes.HasPrefix(head, []byte("\xff\xfe")) || bytes.HasPrefix(head, []byte("\xfe\xff"))
}

var errBinary = errors.New("binary data in a text file")

// textOnly is a writer that fails at a zero byte: a file that starts as
// text and goes on as binary isn't text.
type textOnly struct{}

func (textOnly) Write(b []byte) (int, error) {
	if bytes.IndexByte(b, 0) >= 0 {
		return 0, errBinary
	}
	return len(b), nil
}
