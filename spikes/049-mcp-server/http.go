package mcpserver

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Option B: the app serves MCP itself over Streamable HTTP, on
// 127.0.0.1 only, at /mcp. Each request needs the bearer token. The
// Host header must be the loopback address and port (no DNS rebinding:
// a page on evil.example resolved to 127.0.0.1 sends Host: evil.example),
// and a request with an Origin header is refused (no browser page may
// call it). Bodies must be application/json, which a page can't send
// without a CORS preflight. Answers are plain JSON, which the
// transport allows; there is no server-sent stream (GET is 405).

// HTTPFile is where the spike writes the URL and token for its own
// harness; a build would show them in Settings, for the user to copy
// into the client.
const HTTPFile = "mcp-http-spike.json"

// HTTPServer is option B.
type HTTPServer struct {
	Tools  *Tools
	Token  string
	Writes bool
	Log    *slog.Logger

	addr string // 127.0.0.1:port, for the Host check

	mu       sync.Mutex
	sessions map[string]*httpSession
	seq      uint64
}

// httpSession is a session and when it was last used.
type httpSession struct {
	sess *Session
	used time.Time
	seq  uint64 // the order of use: the lowest was used longest ago
}

// Sessions: at most maxSessions; one unused for sessionIdle ends. A new
// session past the cap ends the one used longest ago, and a client whose
// session ended gets 404 and starts a new one, as MCP says.
const (
	maxSessions = 64
	sessionIdle = time.Hour
)

// maxBody bounds a request body.
const maxBody = 4 << 20

// ListenHTTP serves on 127.0.0.1:port (0 for a random one) and writes
// root\mcp-http-spike.json. It returns the server and its listener.
func ListenHTTP(root string, port int, t *Tools, writes bool, log *slog.Logger) (*HTTPServer, net.Listener, error) {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return nil, nil, err
	}
	s := &HTTPServer{Tools: t, Token: NewToken(), Writes: writes, Log: log, addr: ln.Addr().String(), sessions: map[string]*httpSession{}}
	b, _ := json.Marshal(map[string]string{"url": "http://" + s.addr + "/mcp", "token": s.Token})
	if err := writeFileAtomic(filepath.Join(root, HTTPFile), b); err != nil {
		ln.Close()
		return nil, nil, err
	}
	return s, ln, nil
}

// Remove deletes the file ListenHTTP wrote.
func RemoveHTTPFile(root string) { os.Remove(filepath.Join(root, HTTPFile)) }

// Addr is the server's address.
func (s *HTTPServer) Addr() string { return s.addr }

// NewHTTPServer is the handler alone, for tests; addr is what the Host
// header must be.
func NewHTTPServer(t *Tools, token, addr string, writes bool) *HTTPServer {
	return &HTTPServer{Tools: t, Token: token, Writes: writes, Log: slog.New(slog.DiscardHandler), addr: addr, sessions: map[string]*httpSession{}}
}

func (s *HTTPServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	code := s.serve(w, r)
	s.Log.Info("mcp http", "method", r.Method, "path", r.URL.Path, "code", code, "took", time.Since(start).Round(time.Microsecond))
}

func (s *HTTPServer) serve(w http.ResponseWriter, r *http.Request) int {
	fail := func(code int, msg string) int {
		http.Error(w, msg, code)
		return code
	}
	if !s.hostOK(r.Host) {
		return fail(http.StatusForbidden, "wrong Host")
	}
	if r.Header.Get("Origin") != "" {
		return fail(http.StatusForbidden, "requests from web pages are refused")
	}
	if r.URL.Path != "/mcp" {
		return fail(http.StatusNotFound, "not found")
	}
	auth, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || subtle.ConstantTimeCompare([]byte(auth), []byte(s.Token)) != 1 {
		w.Header().Set("WWW-Authenticate", `Bearer realm="jenab"`)
		return fail(http.StatusUnauthorized, "the request needs Jenab's MCP token")
	}
	switch r.Method {
	case http.MethodPost:
	case http.MethodDelete: // the client ends its session
		s.mu.Lock()
		delete(s.sessions, r.Header.Get("Mcp-Session-Id"))
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
		return http.StatusNoContent
	default:
		w.Header().Set("Allow", "POST, DELETE")
		return fail(http.StatusMethodNotAllowed, "POST only; this server sends no stream")
	}
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		return fail(http.StatusUnsupportedMediaType, "the body must be application/json")
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		return fail(http.StatusRequestEntityTooLarge, "the body is too large")
	}
	var head struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
	}
	if err := json.Unmarshal(body, &head); err != nil {
		return fail(http.StatusBadRequest, "one JSON-RPC message per request")
	}
	var sess *Session
	isInit := head.Method == "initialize"
	if isInit {
		// Kept only once initialize has succeeded, so a bad one takes no
		// place under the cap.
		sess = &Session{Writes: s.Writes}
	} else {
		sess = s.session(r.Header.Get("Mcp-Session-Id"))
		if sess == nil {
			// The app restarted, or the session ended: MCP's answer is
			// 404, and the client starts a new session.
			return fail(http.StatusNotFound, "no such session; initialize again")
		}
	}
	out := sess.Handle(r.Context(), body, func(ctx context.Context, client, tool string, args json.RawMessage) ToolResult {
		return s.Tools.Call(ctx, client, tool, args, s.Writes)
	})
	if isInit {
		var res struct {
			Error json.RawMessage `json:"error"`
		}
		if json.Unmarshal(out, &res) == nil && len(res.Error) == 0 {
			w.Header().Set("Mcp-Session-Id", s.add(sess))
		}
	}
	if out == nil {
		w.WriteHeader(http.StatusAccepted)
		return http.StatusAccepted
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(out)
	return http.StatusOK
}

// hostOK accepts only the loopback address and port, by IP or localhost.
func (s *HTTPServer) hostOK(host string) bool {
	_, port, err := net.SplitHostPort(s.addr)
	if err != nil {
		return false
	}
	return host == "127.0.0.1:"+port || strings.EqualFold(host, "localhost:"+port)
}

// add keeps a new session and returns its ID. It ends sessions unused for
// sessionIdle, and past maxSessions the one used longest ago.
func (s *HTTPServer) add(sess *Session) string {
	sid := NewToken()
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	oldest := ""
	for id, hs := range s.sessions {
		if now.Sub(hs.used) > sessionIdle {
			delete(s.sessions, id)
			continue
		}
		if oldest == "" || hs.seq < s.sessions[oldest].seq {
			oldest = id
		}
	}
	if len(s.sessions) >= maxSessions && oldest != "" {
		delete(s.sessions, oldest)
		s.Log.Info("mcp http: too many sessions; the one used longest ago ended")
	}
	s.seq++
	s.sessions[sid] = &httpSession{sess: sess, used: now, seq: s.seq}
	return sid
}

// session is the session sid, nil if it ended; it marks it used.
func (s *HTTPServer) session(sid string) *Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	hs := s.sessions[sid]
	if hs == nil {
		return nil
	}
	if time.Since(hs.used) > sessionIdle {
		delete(s.sessions, sid)
		return nil
	}
	s.seq++
	hs.used, hs.seq = time.Now(), s.seq
	return hs.sess
}

// Sessions is how many sessions are kept; for tests.
func (s *HTTPServer) Sessions() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sessions)
}
