package speed

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// wire is a line with a rate in each direction, shared by all its connections.
// A writer goes on when the line has taken what it wrote, and it arrives a while
// later. Together with a pretend clock the numbers are exact.
type wire struct {
	down, up *bucket
	delay    time.Duration // one way
	calls    chan net.Conn
	done     chan struct{}
}

func newWire(down, up float64, delay time.Duration) *wire {
	return &wire{down: &bucket{rate: down}, up: &bucket{rate: up}, delay: delay, calls: make(chan net.Conn), done: make(chan struct{})}
}

type bucket struct {
	mu   sync.Mutex
	rate float64 // bytes in a second
	free time.Time
}

// take returns when the last of n bytes is on the line.
func (b *bucket) take(n int) time.Time {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	if b.free.Before(now) {
		b.free = now
	}
	b.free = b.free.Add(time.Duration(float64(n) / b.rate * float64(time.Second)))
	return b.free
}

func (w *wire) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	up, down := newHalf(), newHalf()
	here := &end{in: down, out: up, onto: w.up, delay: w.delay}
	there := &end{in: up, out: down, onto: w.down, delay: w.delay}
	select {
	case w.calls <- there:
		return here, nil
	case <-w.done:
	case <-ctx.Done():
	}
	return nil, net.ErrClosed
}

func (w *wire) Accept() (net.Conn, error) {
	select {
	case c := <-w.calls:
		return c, nil
	case <-w.done:
		return nil, net.ErrClosed
	}
}

func (w *wire) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1} }

func (w *wire) Close() error {
	select {
	case <-w.done:
	default:
		close(w.done)
	}
	return nil
}

// half is one direction of a connection.
type half struct {
	pieces chan parcel
	gone   chan struct{}
	once   sync.Once
}

type parcel struct {
	data []byte
	at   time.Time
}

func newHalf() *half { return &half{pieces: make(chan parcel, 1<<16), gone: make(chan struct{})} }

func (h *half) close() { h.once.Do(func() { close(h.gone) }) }

type end struct {
	in, out *half
	onto    *bucket
	delay   time.Duration
	rest    []byte

	mu   sync.Mutex
	by   chan struct{} // closed when the time to read is over
	stop *time.Timer
}

func (c *end) Write(b []byte) (n int, err error) {
	for len(b) > 0 {
		part := b[:min(len(b), 4<<10)]
		sent := c.onto.take(len(part))
		// Something small never has to wait for room. Otherwise the last word of a
		// connection would hold up the one who closes it.
		if len(part) > 1<<10 {
			time.Sleep(time.Until(sent))
		}
		select {
		case <-c.out.gone:
			return n, io.ErrClosedPipe
		case <-c.in.gone:
			return n, io.ErrClosedPipe
		case c.out.pieces <- parcel{bytes.Clone(part), sent.Add(c.delay)}:
		}
		n += len(part)
		b = b[len(part):]
	}
	return n, nil
}

func (c *end) Read(b []byte) (int, error) {
	if len(c.rest) == 0 {
		c.mu.Lock()
		by := c.by
		c.mu.Unlock()
		take := func(p parcel) {
			time.Sleep(time.Until(p.at))
			c.rest = p.data
		}
		select {
		case p := <-c.in.pieces: // what is on its way arrives, also after the end
			take(p)
		default:
			select {
			case p := <-c.in.pieces:
				take(p)
			case <-c.in.gone:
				return 0, io.EOF
			case <-c.out.gone:
				return 0, io.ErrClosedPipe
			case <-by:
				return 0, os.ErrDeadlineExceeded
			}
		}
	}
	n := copy(b, c.rest)
	c.rest = c.rest[n:]
	return n, nil
}

func (c *end) Close() error {
	c.out.close()
	c.in.close()
	return nil
}

func (c *end) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stop != nil {
		c.stop.Stop()
	}
	by := make(chan struct{})
	c.by, c.stop = by, nil
	if !t.IsZero() {
		c.stop = time.AfterFunc(time.Until(t), func() { close(by) })
	}
	return nil
}

func (c *end) SetDeadline(t time.Time) error    { return c.SetReadDeadline(t) }
func (c *end) SetWriteDeadline(time.Time) error { return nil }
func (c *end) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (c *end) RemoteAddr() net.Addr             { return &net.TCPAddr{} }

// site is a pretend server of both kinds.
type site struct {
	*httptest.Server
	wire     *wire
	kind     string
	requests atomic.Int64
	open     atomic.Int64
	most     atomic.Int64
	mu       sync.Mutex
	heads    []http.Header
	paths    map[string]int
	// answer may take a request over.
	answer func(w http.ResponseWriter, r *http.Request) bool
}

func newSite(t *testing.T, kind string, w *wire) *site {
	s := &site{wire: w, kind: kind, paths: map[string]int{}}
	s.Server = &httptest.Server{Listener: w, Config: &http.Server{Handler: http.HandlerFunc(s.serve), ErrorLog: log.New(io.Discard, "", 0)}}
	s.Config.ConnState = func(_ net.Conn, st http.ConnState) {
		switch st {
		case http.StateNew:
			s.most.Store(max(s.most.Load(), s.open.Add(1)))
		case http.StateClosed, http.StateHijacked:
			s.open.Add(-1)
		}
	}
	s.EnableHTTP2 = true // the client must not use it
	s.StartTLS()
	t.Cleanup(s.Close)
	return s
}

func (s *site) serve(w http.ResponseWriter, r *http.Request) {
	s.requests.Add(1)
	s.mu.Lock()
	s.heads = append(s.heads, r.Header.Clone())
	s.paths[r.Method+" "+r.URL.Path+" "+r.Proto]++
	s.mu.Unlock()
	if s.answer != nil && s.answer(w, r) {
		return
	}
	size := int64(0)
	switch {
	case r.Method == http.MethodPost:
		_, _ = io.Copy(io.Discard, r.Body)
		return
	case strings.HasSuffix(r.URL.Path, "/__down"):
		size, _ = strconv.ParseInt(r.URL.Query().Get("bytes"), 10, 64)
	case strings.HasSuffix(r.URL.Path, "/garbage.php"):
		n, _ := strconv.ParseInt(r.URL.Query().Get("ckSize"), 10, 64)
		size = n * mib
	}
	if size > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		_, _ = io.Copy(w, &noise{left: size})
	}
}

// run measures with a short plan. The kind only decides the paths here: the real
// address of the first kind is never asked.
func (s *site) run(ctx context.Context, p plan, report func(Progress)) (Numbers, error) {
	if report == nil {
		report = func(Progress) {}
	}
	pool := x509.NewCertPool()
	pool.AddCert(s.Certificate())
	c := Client{Roots: pool, plan: p, dial: s.wire.dial}
	return c.Run(ctx, Server{Kind: s.kind, URL: s.URL}, report)
}

func about(t *testing.T, name string, got *float64, want, off float64) {
	t.Helper()
	if got == nil || *got < want*(1-off) || *got > want*(1+off) {
		g := "nothing"
		if got != nil {
			g = strconv.FormatFloat(*got, 'f', 3, 64)
		}
		t.Errorf("%s: %s instead of about %v", name, g, want)
	}
}

// The line has a known rate in each direction, and both kinds of servers say so.
func TestKnownRates(t *testing.T) {
	for _, kind := range []string{Cloudflare, LibreSpeed} {
		for name, line := range map[string]struct {
			down, up float64 // bytes in a second
			delay    time.Duration
			off      float64 // what everything else on the line takes, as a share
		}{
			"usual": {5e6, 2e6, 10 * time.Millisecond, 0.03}, "slow": {100e3, 50e3, 40 * time.Millisecond, 0.07}, "far away": {2e6, 2e6, 300 * time.Millisecond, 0.05}, "fast": {40e6, 30e6, time.Millisecond, 0.03},
		} {
			t.Run(kind+" "+name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					s := newSite(t, kind, newWire(line.down, line.up, line.delay))
					var seen []Progress
					began := time.Now()
					n, err := s.run(t.Context(), usual, func(p Progress) { seen = append(seen, p) })
					took := time.Since(began)
					if err != nil || n.Why != nil {
						t.Fatal(err, n.Why)
					}
					// TLS and HTTP take a little of the line for themselves.
					about(t, "download", n.Down, line.down*8/1e6, line.off)
					about(t, "upload", n.Up, line.up*8/1e6, 2*line.off)
					about(t, "round trip", n.Idle, 2*ms(line.delay), 0.1+1/ms(line.delay))
					if n.Jitter == nil || n.DownLoaded == nil || n.UpLoaded == nil || *n.DownLoaded < *n.Idle || *n.UpLoaded < *n.Idle {
						t.Errorf("round trips: %+v", n)
					}
					if n.Received == 0 || n.Sent == 0 {
						t.Errorf("%d bytes received and %d sent", n.Received, n.Sent)
					}
					phases, before := []string{}, Progress{}
					for _, p := range seen {
						if len(phases) == 0 || phases[len(phases)-1] != p.Phase {
							phases = append(phases, p.Phase)
						}
						if p.Percent < before.Percent || p.Percent > 100 || p.Bytes < before.Bytes {
							t.Errorf("%+v after %+v", p, before)
						}
						before = p
					}
					if strings.Join(phases, " ") != "latency download upload" || before.Percent < 98 || before.Mbps == nil || before.Ms == nil {
						t.Errorf("phases %v, at the end %+v", phases, before)
					}
					if most := int(took/usual.report) + 3; len(seen) > most {
						t.Errorf("%d reports in %v", len(seen), took)
					}
					// Six for the bytes and one for the round trip. Those of the phase
					// before may still be closing.
					if s.most.Load() > 14 {
						t.Errorf("%d connections at once", s.most.Load())
					}
					s.mu.Lock()
					defer s.mu.Unlock()
					for path := range s.paths {
						if !strings.HasSuffix(path, " HTTP/1.1") {
							t.Errorf("asked with %s", path)
						}
					}
					for _, h := range s.heads {
						if h.Get("User-Agent") != "speed-test" || h.Get("Cookie") != "" || h.Get("Referer") != "" || h.Get("Accept-Language") != "" {
							t.Fatalf("the request says too much: %v", h)
						}
					}
				})
			})
		}
	}
}

// What the server says about the time it worked does not belong to the line.
func TestTimeOfTheServer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSite(t, Cloudflare, newWire(20e6, 20e6, 5*time.Millisecond))
		s.answer = func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Query().Get("bytes") == "0" {
				time.Sleep(60 * time.Millisecond)
				w.Header().Set("Server-Timing", "cfRequestDuration;dur=40.5, other;dur=1000")
				return true
			}
			return false
		}
		n, err := s.run(t.Context(), usual, nil)
		if err != nil {
			t.Fatal(err)
		}
		about(t, "round trip", n.Idle, 29.5, 0.02)
	})
	for header, want := range map[string]time.Duration{"": 0, "a;dur=2": 2 * time.Millisecond, `a;desc="x";dur="3"`: 3 * time.Millisecond, "a;dur=-5": 0, "a;dur=NaN": 0, "a;dur=99999999": 0, "a, b;dur=4": 0} {
		if got := serverTime(header); got != want {
			t.Errorf("%q: %v instead of %v", header, got, want)
		}
	}
}

// Every way in which a server can let us down. None of them gives a number that
// was not measured, and none is a zero.
func TestServersThatFail(t *testing.T) {
	post := func(r *http.Request) bool { return r.Method == http.MethodPost }
	get := func(r *http.Request) bool { return r.URL.Query().Get("ckSize") != "" } // the small answer is a GET too
	every := func(*http.Request) bool { return true }
	status := func(code int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }
	}
	hangUp := func(w http.ResponseWriter, _ *http.Request) { panic(http.ErrAbortHandler) }
	for name, c := range map[string]struct {
		when     func(*http.Request) bool
		do       http.HandlerFunc
		err      error // no result at all
		why      error
		down, up bool
	}{
		"everything is refused": {when: every, do: status(403), err: ErrServer},
		"too many requests":     {when: every, do: status(429), err: ErrBusy},
		"it hangs up":           {when: every, do: hangUp, err: ErrServer},
		"it says nothing":       {when: every, do: func(http.ResponseWriter, *http.Request) { time.Sleep(time.Hour) }, err: ErrServer},
		"it sends us away":      {when: every, do: func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "https://192.0.2.1/", 302) }, err: ErrServer},
		"a header without an end": {when: every, do: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X", strings.Repeat("x", 1<<20))
		}, err: ErrServer},
		"no download":       {when: get, do: status(404), why: ErrServer, up: true},
		"an empty download": {when: get, do: status(200), why: ErrServer, up: true},
		"the download stands still": {when: get, do: func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(make([]byte, 1000))
			w.(http.Flusher).Flush()
			time.Sleep(time.Hour)
		}, why: ErrServer, up: true},
		"too many downloads":       {when: get, do: status(429), err: ErrBusy},
		"no upload":                {when: post, do: status(500), why: ErrServer, down: true},
		"the upload is cut off":    {when: post, do: hangUp, why: ErrServer, down: true},
		"too many uploads":         {when: post, do: status(429), why: ErrBusy, down: true},
		"the upload is never read": {when: post, do: func(http.ResponseWriter, *http.Request) { time.Sleep(time.Hour) }, why: ErrServer, down: true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := newSite(t, LibreSpeed, newWire(5e6, 5e6, 5*time.Millisecond))
				s.answer = func(w http.ResponseWriter, r *http.Request) bool {
					if c.when(r) {
						c.do(w, r)
						return true
					}
					return false
				}
				began := time.Now()
				n, err := s.run(t.Context(), usual, nil)
				if !errors.Is(err, c.err) || err == nil && !errors.Is(n.Why, c.why) {
					t.Fatalf("ended with %v and %v", err, n.Why)
				}
				if (n.Down != nil) != c.down || (n.Up != nil) != c.up {
					t.Errorf("download %v, upload %v", n.Down, n.Up)
				}
				if took := time.Since(began); took > 40*time.Second {
					t.Errorf("it took %v", took)
				}
				if errors.Is(c.err, ErrServer) && s.requests.Load() > 6 {
					t.Errorf("a server that does not work was asked %d times", s.requests.Load())
				}
			})
		})
	}
}

// Many servers refuse large uploads, politely or not. Smaller ones do as well.
func TestLargeUploadsAreRefused(t *testing.T) {
	for name, refuse := range map[string]func(w http.ResponseWriter){
		"politely": func(w http.ResponseWriter) { w.WriteHeader(http.StatusRequestEntityTooLarge) },
		"not":      func(http.ResponseWriter) { panic(http.ErrAbortHandler) },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := newSite(t, LibreSpeed, newWire(5e6, 5e6, 5*time.Millisecond))
				var refused atomic.Int64
				s.answer = func(w http.ResponseWriter, r *http.Request) bool {
					if r.ContentLength <= 1_000_000 {
						return false
					}
					refused.Add(1)
					refuse(w)
					return true
				}
				n, err := s.run(t.Context(), usual, nil)
				if err != nil || n.Why != nil {
					t.Fatal(err, n.Why)
				}
				about(t, "upload", n.Up, 40, 0.1)
				if refused.Load() == 0 || refused.Load() > 12 {
					t.Errorf("%d large uploads", refused.Load())
				}
			})
		})
	}
}

// The data has an end. What was measured until then counts when it is enough.
func TestTheDataRunsOut(t *testing.T) {
	enough, little := usual, usual
	enough.limit, little.limit = 20_000_000, 5_000_000 // 4 s and 1 s of this line
	synctest.Test(t, func(t *testing.T) {
		s := newSite(t, Cloudflare, newWire(5e6, 5e6, 5*time.Millisecond))
		n, err := s.run(t.Context(), enough, nil)
		if err != nil {
			t.Fatal(err)
		}
		about(t, "download", n.Down, 40, 0.05)
		if n.Received > 22_000_000 || n.Sent > 22_000_000 {
			t.Errorf("%d and %d bytes for a limit of %d", n.Received, n.Sent, enough.limit)
		}
		if n, err = s.run(t.Context(), little, nil); !errors.Is(err, ErrLimit) || n.Down != nil || n.Up != nil {
			t.Errorf("%v with %+v", err, n)
		}
	})
}

// Whoever ends the test does not wait for it, and nothing goes on afterwards.
func TestCancel(t *testing.T) {
	for _, at := range []string{Latency, Download, Upload} {
		t.Run(at, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := newSite(t, Cloudflare, newWire(5e6, 5e6, 5*time.Millisecond))
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var asked time.Time
				_, err := s.run(ctx, usual, func(p Progress) {
					if p.Phase == at && asked.IsZero() {
						asked = time.Now()
						cancel()
					}
				})
				if took := time.Since(asked); !errors.Is(err, context.Canceled) || took > 100*time.Millisecond {
					t.Errorf("%v after %v", err, took)
				}
				time.Sleep(time.Second)
				before := s.requests.Load()
				time.Sleep(time.Minute)
				if now := s.requests.Load(); now != before || s.open.Load() > 0 {
					t.Errorf("%d requests after the end, %d open connections", now-before, s.open.Load())
				}
			})
		})
	}
}

// The system takes more from a program than it can send. What waits there has
// not arrived anywhere, so it does not count.
func TestWhatWaitsDoesNotCount(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	raw, err := net.Dial("tcp4", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	there, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer there.Close()
	// Every system decides by itself how much it takes. With these sizes most of it
	// has to wait on this side, so "nothing waits" cannot be right anywhere.
	if err := errors.Join(raw.(*net.TCPConn).SetWriteBuffer(1<<20), there.(*net.TCPConn).SetReadBuffer(64<<10)); err != nil {
		t.Fatal(err)
	}
	f := &flow{lines: &lines{sending: true}}
	c := f.add(raw)
	_ = c.SetWriteDeadline(time.Now().Add(300 * time.Millisecond))
	n, _ := io.Copy(c, &noise{left: 1 << 30}) // until nothing more fits; nobody reads
	f.moved.Store(n)
	waits := f.waiting()
	if waits <= n/2 || waits > n {
		t.Fatalf("%d of %d bytes are waiting, and the system says %s here and %s there", waits, n, whatTheSystemSays(raw), whatTheSystemSays(there))
	}
	got, err := io.CopyN(io.Discard, there, f.delivered()) // so much must be there without another byte
	if err != nil || got != n-waits {
		t.Errorf("%d bytes had arrived: %v", got, err)
	}
	c.Close()
	if f.waiting() != 0 {
		t.Error("a closed connection still counts")
	}
}

// A server at home answers fast and says nothing about the line. It does not
// even see a connection, whatever its name leads to.
func TestNearServersAreNotAsked(t *testing.T) {
	var calls atomic.Int64
	h := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	h.Config.ErrorLog = log.New(io.Discard, "", 0)
	h.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			calls.Add(1)
		}
	}
	h.StartTLS()
	defer h.Close()
	_, port, _ := net.SplitHostPort(h.Listener.Addr().String())
	// The last one is what a filter answers for a name that it blocks. A system
	// takes it for this computer, and that would be wrong too.
	for host, want := range map[string]error{"127.0.0.1": ErrNear, "localhost": ErrNear, "0.0.0.0": ErrServer} {
		s := Server{Kind: LibreSpeed, URL: "https://" + net.JoinHostPort(host, port) + "/", Far: true}
		if n, err := (Client{}).Run(t.Context(), s, func(Progress) {}); !errors.Is(err, want) || n.Down != nil {
			t.Errorf("%s: %v %+v", host, err, n)
		}
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("it saw %d connections", n)
	}
	// Through a tunnel the counters decide, so there it is asked.
	if _, err := (Client{}).Run(t.Context(), Server{Kind: LibreSpeed, URL: h.URL}, func(Progress) {}); errors.Is(err, ErrNear) || calls.Load() == 0 {
		t.Errorf("%v after %d connections", err, calls.Load())
	}
}

func TestNear(t *testing.T) {
	own := []netip.Prefix{netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("2001:db8:1:2::/64")}
	for addr, want := range map[string]bool{
		"192.168.1.5": true, "10.0.0.1": true, "172.16.0.1": true, "::ffff:192.168.1.5": true, "127.0.0.1": true, "::1": true,
		"169.254.1.1": true, "fe80::1%eth0": true, "fd00::1": true, "0.0.0.0": false, "203.0.113.9": true, "2001:db8:1:2::9": true, "2001:db8:1:2::9%eth0": true,
		"198.51.100.10": false, "2001:db8:1:3::9": false, "172.32.0.1": false, "100.64.0.1": false,
	} {
		if got := near(netip.MustParseAddr(addr), own); got != want {
			t.Errorf("%s: %v", addr, got)
		}
	}
	if len(ownNetworks()) == 0 {
		t.Error("this computer has no network, not even its own")
	}
}

func TestServers(t *testing.T) {
	for s, ok := range map[Server]bool{
		{Kind: Cloudflare, URL: CloudflareURL}: true, {Kind: Cloudflare, URL: CloudflareURL + "/"}: false, {Kind: Cloudflare, URL: "https://speed.example"}: false, {Kind: Cloudflare, URL: ""}: false,
		{Kind: LibreSpeed, URL: "https://speed.example/backend"}: true, {Kind: LibreSpeed, URL: "https://speed.example:8443"}: true, {Kind: LibreSpeed, URL: "https://[2001:db8::1]/"}: true,
		{Kind: LibreSpeed, URL: "http://speed.example/"}: false, {Kind: LibreSpeed, URL: "https://a:b@speed.example/"}: false, {Kind: LibreSpeed, URL: "https://speed.example/?x=1"}: false, {Kind: LibreSpeed, URL: "https://speed.example/?"}: false,
		{Kind: LibreSpeed, URL: "https://speed.example/#x"}: false, {Kind: LibreSpeed, URL: "https://speed.example/#"}: false, {Kind: LibreSpeed, URL: "https:///x"}: false, {Kind: LibreSpeed, URL: "file:///etc/passwd"}: false,
		{Kind: LibreSpeed, URL: "https://speed.example/" + strings.Repeat("x", 500)}: false, {Kind: "other", URL: CloudflareURL}: false, {}: false,
	} {
		if s.Valid() != ok {
			t.Errorf("%s %.80q: %v", s.Kind, s.URL, !ok)
		}
	}
	if s := (Server{Kind: LibreSpeed, URL: "https://speed.example:8443/backend/"}); s.Host() != "speed.example:8443" || !strings.HasPrefix(s.pull(onePull), "https://speed.example:8443/backend/garbage.php?ckSize=23&r=") || !strings.HasPrefix(s.push(), "https://speed.example:8443/backend/empty.php?r=") {
		t.Errorf("%s %s %s", s.Host(), s.pull(onePull), s.push())
	}
	if s := (Server{Kind: Cloudflare, URL: CloudflareURL}); s.pull(onePull) != "https://speed.cloudflare.com/__down?bytes=25000000" || s.small() != "https://speed.cloudflare.com/__down?bytes=0" || s.push() != "https://speed.cloudflare.com/__up" {
		t.Errorf("%s %s %s", s.pull(onePull), s.small(), s.push())
	}
}

func TestArithmetic(t *testing.T) {
	if got := Mbps(12_500_000, time.Second); got != 100 {
		t.Errorf("12.5 MB in a second are %v Mbps", got)
	}
	for in, want := range map[float64]float64{94.1234: 94.12, 1234.56: 1235, 0.00123456: 0.001235, 9.99999: 10} {
		if got := tidy(in); got == nil || *got != want {
			t.Errorf("%v became %v", in, got)
		}
	}
	if tidy(0) != nil || tidy(-1) != nil {
		t.Error("a zero was taken for a number")
	}
	d := []time.Duration{10, 30, 20, 40}
	if median(d) != 25 || median(d[:3]) != 20 || jitter(d) != 16 {
		t.Errorf("%v %v %v", median(d), median(d[:3]), jitter(d))
	}
	if usual.streams != 6 || usual.each != 10*time.Second || usual.skip != 2*time.Second || usual.limit != 500_000_000 || usual.pings != 20 {
		t.Errorf("the plan is not the one that people are told: %+v", usual)
	}
}
