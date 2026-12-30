package api

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"html/template"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"time"

	"github.com/train-cell/cavevpn/internal/combined"
	"github.com/train-cell/cavevpn/internal/crash"
	"github.com/train-cell/cavevpn/internal/gatewaystore"
	"github.com/train-cell/cavevpn/internal/invite"
	"github.com/train-cell/cavevpn/internal/nethelper"
	"github.com/train-cell/cavevpn/internal/netstate"
)

// Self is what a device may know about itself.
type Self struct {
	SchemaVersion int               `json:"schemaVersion"`
	Gateway       string            `json:"gateway"`
	Code          string            `json:"code"`
	Device        string            `json:"device"`
	DeviceCode    string            `json:"deviceCode"`
	Status        string            `json:"status"`
	ExpiresAt     *time.Time        `json:"expiresAt"`
	Group         string            `json:"group"`
	Mode          netstate.Mode     `json:"mode"`
	Filters       []string          `json:"filters"`
	Combined      bool              `json:"combined"`
	Resolver      string            `json:"resolver"`
	Gate          string            `json:"gate"`
	Verdict       *combined.Verdict `json:"verdict"`
	At            time.Time         `json:"at"`

	exit string // which one its profile uses, for the program only
}

// SelfListen returns the server that devices reach inside the tunnel. A device
// is known by its address: WireGuard drops everything a device sends from
// another one, and the rules of the kernel let nobody in from outside. Nothing
// in a request can change who is asking.
func (s *Server) SelfListen() *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/self/health", s.guest(s.selfHealth))
	mux.HandleFunc("POST /v1/self/confirm", s.guest(s.selfConfirm))
	mux.HandleFunc("GET /{$}", s.guest(s.selfPage))
	mux.HandleFunc("POST /{$}", s.guest(s.selfForm))
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { s.fail(w, refuse("NOT_FOUND", "route")) })
	running := make(chan struct{}, 64)
	limit := &bucket{per: 50, burst: 200}
	return &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			harden(h)
			// The page is one file with its style inside, and no script.
			h.Set("Content-Security-Policy", "default-src 'none'; style-src 'sha256-"+selfStyleHash+"'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
			select {
			case running <- struct{}{}:
				defer func() { <-running }()
			default:
				s.failWith(w, http.StatusTooManyRequests, refuse("BUSY", "too-many-requests"))
				return
			}
			if !limit.take() {
				h.Set("Retry-After", "1")
				s.failWith(w, http.StatusTooManyRequests, refuse("BUSY", "too-many-requests"))
				return
			}
			mux.ServeHTTP(w, r)
		}),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 40 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8 << 10,
		ErrorLog: slog.NewLogLogger(slog.DiscardHandler, slog.LevelError),
	}
}

// ServeInside answers the desktop app, which asks with one datagram before the
// tunnel of the system exists. The same rule holds: the address says who asks.
func (s *Server) ServeInside(ctx context.Context, c net.PacketConn) error {
	limit := &bucket{per: 50, burst: 200}
	running := make(chan struct{}, 16)
	defer context.AfterFunc(ctx, func() { _ = c.Close() })()
	b := make([]byte, invite.MaxInside+1)
	for {
		n, to, err := c.ReadFrom(b)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return err
		}
		var q invite.Ask
		from, err := netip.ParseAddrPort(to.String())
		if err != nil || !limit.take() || invite.ParseInside(b[:n], &q) != nil || q.SchemaVersion != 1 || !idemKey.MatchString(q.ID) {
			continue
		}
		select {
		case running <- struct{}{}:
		default:
			continue // the app asks again
		}
		go func() {
			defer func() { <-running }()
			ctx, cancel := context.WithTimeout(ctx, requestTime)
			defer cancel()
			defer crash.Report()
			if out, err := invite.Seal(s.Key, s.inside(ctx, from.Addr().Unmap(), q)); err == nil {
				_, _ = c.WriteTo(out, to)
			}
		}()
	}
}

func (s *Server) inside(ctx context.Context, from netip.Addr, q invite.Ask) invite.Answer {
	a := invite.Answer{SchemaVersion: 1, ID: q.ID, Device: from}
	var err error
	if q.Code != "" {
		_, err = s.Devices.Arrived(ctx, from, q.Code)
	}
	var v Self
	if err == nil {
		v, err = s.self(ctx, from)
	}
	if err != nil {
		a.ReasonCode, a.Detail = nethelper.Code(err), nethelper.Detail(err)
		if a.ReasonCode == "" {
			a.ReasonCode, a.Detail = "INTERNAL", ""
		}
		return a
	}
	a.Status, a.Mode, a.Group, a.Gate, a.ExpiresAt = v.Status, v.Mode, v.Group, v.Gate, v.ExpiresAt
	a.Filters = append([]string{}, v.Filters...)
	if v.exit != "" {
		if h, err := s.Helper.Hello(ctx); err == nil {
			for _, e := range h.Exits {
				if e.ID != v.exit {
					continue
				}
				for _, x := range []netip.Addr{e.Expected4, e.Expected6} {
					if x.IsValid() {
						a.Expected = append(a.Expected, x)
					}
				}
			}
		}
	}
	return a
}

func (s *Server) guest(run func(w http.ResponseWriter, r *http.Request, from netip.Addr) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		from, err := netip.ParseAddrPort(r.RemoteAddr)
		at, _ := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
		if err != nil || at == nil || r.Host != at.String() {
			// The name in the request has to be the address it came to, or a website
			// could point its own name here.
			s.fail(w, refuse("PERMISSION_DENIED", "host"))
			return
		}
		if o := r.Header.Get("Origin"); o != "" && o != "http://"+r.Host {
			s.fail(w, refuse("PERMISSION_DENIED", "origin"))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), requestTime)
		defer cancel()
		if err := run(w, r.WithContext(ctx), from.Addr().Unmap()); err != nil {
			s.fail(w, err)
		}
	}
}

func (s *Server) self(ctx context.Context, from netip.Addr) (Self, error) {
	d, err := s.Devices.At(ctx, from)
	if err != nil {
		return Self{}, err
	}
	who := s.Devices.Who()
	v := Self{SchemaVersion: 1, Gateway: who.Label, Code: who.Code(), Device: d.Name, DeviceCode: netstate.KeyCode(d.PublicKey), Status: d.Status, ExpiresAt: cmp.Or(d.ExpiresAt, d.AccessEndsAt), Filters: []string{}, Gate: "unknown", At: time.Now().UTC()}
	var p netstate.Policy
	if err := s.Store.Do(ctx, func(t *gatewaystore.Tx) (err error) {
		if p, err = t.ActivePolicy(); err != nil {
			return err
		}
		groups, err := t.Groups()
		for _, g := range groups {
			if g.ID == d.GroupID {
				v.Group = g.Name
			}
		}
		return err
	}); err != nil {
		return v, missing(err, "policy")
	}
	v.Resolver = s.resolverID(p)
	pr := p.ProfileOf(netstate.Peer{ID: d.ID, GroupID: d.GroupID})
	if pr == nil {
		v.Gate = "closed"
		return v, nil
	}
	v.Mode, v.Filters, v.Combined, v.exit = pr.Mode, pr.Filters, pr.Combined, pr.ExitID
	if d.Status != gatewaystore.Active {
		v.Gate = "closed"
		return v, nil
	}
	st, err := s.Helper.Status(ctx)
	if err != nil {
		return v, nil // the screen shows "unknown" instead of an old answer
	}
	look := picture{status: &st}
	if h := look.health(pr.ID); h != nil {
		e := combined.Evaluate(*pr, *h)
		v.Gate, v.Verdict = h.Gate, &e
	}
	for _, g := range st.Held {
		if g == d.GroupID {
			v.Gate = "held"
		}
	}
	return v, nil
}

func (s *Server) selfHealth(w http.ResponseWriter, r *http.Request, from netip.Addr) error {
	v, err := s.self(r.Context(), from)
	if err != nil {
		return err
	}
	s.answer(w, http.StatusOK, v)
	return nil
}

func (s *Server) selfConfirm(w http.ResponseWriter, r *http.Request, from netip.Addr) error {
	var q struct {
		Code string `json:"code"`
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1024))
	if err != nil {
		return refuse("INVALID_REQUEST", "too-large")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if d.Decode(&q) != nil || r.Header.Get("Content-Type") != "application/json" {
		return refuse("INVALID_REQUEST", "body")
	}
	if _, err := s.Devices.Arrived(r.Context(), from, q.Code); err != nil {
		return err
	}
	return s.selfHealth(w, r, from)
}

func (s *Server) selfForm(w http.ResponseWriter, r *http.Request, from netip.Addr) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	if err := r.ParseForm(); err != nil {
		return refuse("INVALID_REQUEST", "body")
	}
	if _, err := s.Devices.Arrived(r.Context(), from, r.PostForm.Get("code")); err != nil {
		return err
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
	return nil
}

// selfPage is for phones and televisions that use another WireGuard app. It
// works without any script.
func (s *Server) selfPage(w http.ResponseWriter, r *http.Request, from netip.Addr) error {
	v, err := s.self(r.Context(), from)
	if err != nil {
		return err
	}
	var b bytes.Buffer
	if err := selfTemplate.Execute(&b, map[string]any{"V": v, "Style": template.CSS(selfStyle), "Waiting": v.Status == gatewaystore.Pending, "Open": v.Status == gatewaystore.Active && v.Gate == "open"}); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(b.Bytes())
	return nil
}
