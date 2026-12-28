// Package ipc is the core↔agent authenticated local channel (BE-02, P05-03):
// Unix domain socket with OS peer-credential verification (SO_PEERCRED on
// Linux, LOCAL_PEERCRED on macOS), strict schemaVersion check (E01-01),
// 64 KiB payload cap, command allowlist, revision locking (STALE_REVISION),
// idempotency replay vs conflict (E01-02), and bounded timeouts. No TCP.
package ipc

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"os"
	"sync"
	"time"
)

const (
	SupportedSchemaVersion = 1
	MaxMessageBytes        = 64 * 1024
)

type Request struct {
	SchemaVersion    int             `json:"schemaVersion"`
	RequestID        string          `json:"requestId"`
	Command          string          `json:"command"`
	ExpectedRevision *uint64         `json:"expectedRevision,omitempty"`
	IdempotencyKey   string          `json:"idempotencyKey,omitempty"`
	Payload          json.RawMessage `json:"payload"`
}

type Response struct {
	OK         bool            `json:"ok"`
	Revision   uint64          `json:"revision"`
	Result     json.RawMessage `json:"result,omitempty"`
	ReasonCode string          `json:"reasonCode,omitempty"`
	Error      string          `json:"error,omitempty"`
}

type idemRecord struct {
	digest string
	resp   Response
}

type Handler func(cred PeerCred, cmd string, payload json.RawMessage) (json.RawMessage, string, bool)

type Server struct {
	ln       net.Listener
	h        Handler
	allowed  map[string]bool
	mu       sync.Mutex
	revision uint64
	idem     map[string]idemRecord
	closed   chan struct{}
}

func Serve(path string, allowedCommands []string, h Handler) (*Server, error) {
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	allow := map[string]bool{}
	for _, c := range allowedCommands {
		allow[c] = true
	}
	s := &Server{
		ln:      ln,
		h:       h,
		allowed: allow,
		idem:    map[string]idemRecord{},
		closed:  make(chan struct{}),
	}
	go s.accept()
	return s, nil
}

func (s *Server) Close() {
	select {
	case <-s.closed:
	default:
		close(s.closed)
	}
	_ = s.ln.Close()
}

func (s *Server) Revision() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.revision
}

func (s *Server) accept() {
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handle(c)
	}
}

func digestPayload(cmd string, payload json.RawMessage) string {
	h := sha256.New()
	h.Write([]byte(cmd))
	h.Write([]byte{0})
	h.Write(bytes.TrimSpace(payload))
	return hex.EncodeToString(h.Sum(nil))
}

func (s *Server) handle(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))

	uc, ok := c.(*net.UnixConn)
	if !ok {
		return
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return
	}
	var cred PeerCred
	var okc bool
	_ = raw.Control(func(fd uintptr) {
		cred, okc = peerCred(fd)
	})
	if !okc || cred.Uid != os.Getuid() {
		_ = json.NewEncoder(c).Encode(Response{
			OK:         false,
			ReasonCode: "PERMISSION_DENIED",
			Error:      "unauthorized peer credentials",
		})
		return
	}

	limited := io.LimitReader(c, MaxMessageBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil || len(body) > MaxMessageBytes {
		_ = json.NewEncoder(c).Encode(Response{
			OK:         false,
			ReasonCode: "PROFILE_UNSUPPORTED",
			Error:      "message exceeds 64 KiB limit",
		})
		return
	}

	var r Request
	if err := json.Unmarshal(body, &r); err != nil {
		_ = json.NewEncoder(c).Encode(Response{
			OK:         false,
			ReasonCode: "PROFILE_UNSUPPORTED",
			Error:      "invalid JSON envelope",
		})
		return
	}
	if r.SchemaVersion != SupportedSchemaVersion {
		_ = json.NewEncoder(c).Encode(Response{
			OK:         false,
			ReasonCode: "UPDATE_REJECTED",
			Error:      "unsupported schemaVersion",
		})
		return
	}
	if len(s.allowed) > 0 && !s.allowed[r.Command] {
		_ = json.NewEncoder(c).Encode(Response{
			OK:         false,
			ReasonCode: "PERMISSION_DENIED",
			Error:      "command not allowlisted",
		})
		return
	}

	d := digestPayload(r.Command, r.Payload)

	s.mu.Lock()
	if r.IdempotencyKey != "" {
		if prev, hit := s.idem[r.IdempotencyKey]; hit {
			s.mu.Unlock()
			if prev.digest == d {
				_ = json.NewEncoder(c).Encode(prev.resp)
				return
			}
			_ = json.NewEncoder(c).Encode(Response{
				OK:         false,
				Revision:   s.Revision(),
				ReasonCode: "STALE_REVISION",
				Error:      "idempotency key reused with different payload",
			})
			return
		}
	}
	if r.ExpectedRevision != nil && *r.ExpectedRevision != s.revision {
		cur := s.revision
		s.mu.Unlock()
		_ = json.NewEncoder(c).Encode(Response{
			OK:         false,
			Revision:   cur,
			ReasonCode: "STALE_REVISION",
			Error:      "revision mismatch",
		})
		return
	}
	s.mu.Unlock()

	res, reasonErr, mutated := s.h(cred, r.Command, r.Payload)

	s.mu.Lock()
	if reasonErr == "" && mutated {
		s.revision++
	}
	resp := Response{
		OK:         reasonErr == "",
		Revision:   s.revision,
		Result:     res,
		ReasonCode: reasonErr,
	}
	if r.IdempotencyKey != "" && reasonErr == "" {
		s.idem[r.IdempotencyKey] = idemRecord{digest: d, resp: resp}
	}
	s.mu.Unlock()

	_ = json.NewEncoder(c).Encode(resp)
}

// Call dials the Unix socket with a strict timeout, writes one request + EOF,
// and decodes the response.
func Call(path string, r Request, timeout time.Duration) (Response, error) {
	c, err := net.DialTimeout("unix", path, timeout)
	if err != nil {
		return Response{}, err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(timeout))
	b, err := json.Marshal(r)
	if err != nil {
		return Response{}, err
	}
	if _, err := c.Write(b); err != nil {
		return Response{}, err
	}
	if uc, ok := c.(*net.UnixConn); ok {
		_ = uc.CloseWrite()
	}
	var resp Response
	if err := json.NewDecoder(c).Decode(&resp); err != nil {
		return Response{}, err
	}
	return resp, nil
}
