package speed

import (
	"context"
	crand "crypto/rand"
	"crypto/tls"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/train-cell/cavevpn/internal/crash"
)

// test is one run.
type test struct {
	Client
	server Server
	report func(Progress)

	total atomic.Int64 // bytes of both directions
	last  atomic.Int64 // the last round trip, in nanoseconds
}

func (t *test) run(ctx context.Context) (n Numbers, err error) {
	missing := func(err error) {
		if n.Why == nil {
			n.Why = err
		}
	}
	trips, err := t.quiet(ctx)
	if err != nil {
		return n, err
	}
	n.Idle, n.Jitter = tidy(ms(median(trips))), tidy(ms(jitter(trips)))
	if n.Jitter == nil {
		n.Jitter = new(float64) // it was measured, and there was none
	}

	down, err := t.busy(ctx, Download, 10, 55, t.pull)
	n.Received = down.bytes
	if ctx.Err() != nil {
		return n, ctx.Err()
	}
	n.Down, n.DownLoaded = down.mbps, down.loaded
	if err != nil {
		missing(err)
	}
	// A server that wants fewer questions is not asked for the other half.
	if errors.Is(err, ErrBusy) {
		return n, err
	}
	up, err := t.busy(ctx, Upload, 55, 100, t.push)
	n.Sent = up.bytes
	if ctx.Err() != nil {
		return n, ctx.Err()
	}
	n.Up, n.UpLoaded = up.mbps, up.loaded
	if err != nil {
		missing(err)
	}
	if n.Down == nil && n.Up == nil {
		return n, n.Why
	}
	if n.DownLoaded == nil || n.UpLoaded == nil {
		missing(ErrServer)
	}
	return n, nil
}

// client is one connection of its own that is used again and again.
func (t *test) client(lines *lines) *http.Client {
	var only http.Protocols
	only.SetHTTP1(true) // several streams on one connection would share its limits
	dial := t.dial
	if dial == nil {
		d := &net.Dialer{Timeout: pingLimit}
		if t.server.Far {
			// Asked with the very address that is used next, before anything is sent.
			// A name could mean another one a moment later.
			d.ControlContext = func(_ context.Context, _, addr string, _ syscall.RawConn) error {
				if at, err := netip.ParseAddrPort(addr); err != nil || at.Addr().Unmap().IsUnspecified() || near(at.Addr(), ownNetworks()) {
					return ErrNear
				}
				return nil
			}
		}
		dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
			c, err := d.DialContext(ctx, network, addr)
			if errors.Is(err, ErrNear) && blocked(ctx, addr) {
				err = ErrServer
			}
			return c, err
		}
	}
	tr := &http.Transport{ // without a proxy, like the traffic of other programs
		Protocols: &only, MaxConnsPerHost: 1, DisableCompression: true,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: t.Roots}, TLSHandshakeTimeout: pingLimit,
		MaxResponseHeaderBytes: 64 << 10, // a server has no reason to send more, and the default is 10 MiB
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := dial(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			if lines != nil {
				conn = lines.add(conn)
			}
			return conn, nil
		},
	}
	return &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (t *test) request(ctx context.Context, method, to string, body io.Reader, size int64) (*http.Request, error) {
	r, err := http.NewRequestWithContext(ctx, method, to, body)
	if err != nil {
		return nil, ErrServer
	}
	r.Header.Set("User-Agent", "speed-test")
	r.Header.Set("Accept-Encoding", "identity")
	if body != nil {
		r.ContentLength = size
		r.Header.Set("Content-Type", "application/octet-stream")
	}
	return r, nil
}

// judge turns the status of an answer into one of our errors.
func judge(code int) error {
	switch {
	case code == http.StatusOK || code == http.StatusNoContent:
		return nil
	case code == http.StatusTooManyRequests || code == http.StatusServiceUnavailable:
		return ErrBusy
	}
	return ErrServer
}

// ping is one round trip on an open connection: from the moment the question has
// its connection to the first byte of the answer. The time that the server says
// it needed itself does not belong to the line. reused is false when the
// connection was opened for it, and then the number does not count.
func (t *test) ping(ctx context.Context, h *http.Client) (d time.Duration, reused bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, pingLimit)
	defer cancel()
	var asked, answered time.Time
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		// The moment when the question was written would be noted by another
		// goroutine, and nothing says that this one sees it in time.
		GotConn:              func(i httptrace.GotConnInfo) { asked, reused = time.Now(), i.Reused },
		GotFirstResponseByte: func() { answered = time.Now() },
	})
	r, err := t.request(ctx, http.MethodGet, t.server.small(), nil, 0)
	if err != nil {
		return 0, false, err
	}
	resp, err := h.Do(r)
	if errors.Is(err, ErrNear) {
		return 0, false, ErrNear
	}
	if err != nil {
		return 0, false, ErrServer
	}
	defer resp.Body.Close()
	_, err = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if err := errors.Join(judge(resp.StatusCode), err); err != nil {
		if errors.Is(err, ErrBusy) {
			return 0, false, ErrBusy
		}
		return 0, false, ErrServer
	}
	d = answered.Sub(asked)
	if own := serverTime(resp.Header.Get("Server-Timing")); own < d {
		d -= own
	}
	if d <= 0 {
		return 0, false, ErrServer
	}
	t.last.Store(int64(d))
	return d, reused, nil
}

// serverTime reads how long the server says it worked on the question.
func serverTime(header string) time.Duration {
	first, _, _ := strings.Cut(header, ",")
	for _, part := range strings.Split(first, ";") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(part), "dur="); ok {
			if f, err := strconv.ParseFloat(strings.Trim(v, `"`), 64); err == nil && f > 0 && f < 60_000 {
				return time.Duration(f * float64(time.Millisecond))
			}
		}
	}
	return 0
}

// quiet measures the round trip while nothing else goes on.
func (t *test) quiet(ctx context.Context) ([]time.Duration, error) {
	h := t.client(nil)
	defer h.CloseIdleConnections()
	var trips []time.Duration
	var last error
	told := time.Now()
	t.tell(Latency, 0, nil)
	for i := range t.plan.pings + 1 { // the first one opens the connection
		d, reused, err := t.ping(ctx, h)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		switch {
		case errors.Is(err, ErrBusy), errors.Is(err, ErrNear):
			return nil, err
		case err != nil:
			// A server that is not there is not asked twenty times.
			if last = err; i >= 2 && len(trips) == 0 {
				if t.dial == nil && offline() {
					return nil, ErrOffline
				}
				return nil, err
			}
		case reused:
			trips = append(trips, d)
		}
		if time.Since(told) >= t.plan.report {
			told = time.Now()
			t.tell(Latency, 10*i/t.plan.pings, nil)
		}
	}
	if len(trips) < min(fewPings, t.plan.pings) {
		if last == nil {
			last = ErrServer // it closes the connection after every answer
		}
		return nil, last
	}
	return trips, nil
}

// blocked reports whether a name leads to 0.0.0.0, which is what a filter says
// about one that it blocks. Windows has turned that into 127.0.0.1 before it
// connects, so only the name itself can tell.
func blocked(ctx context.Context, addr string) bool {
	host, _, _ := net.SplitHostPort(addr)
	all, _ := net.DefaultResolver.LookupNetIP(ctx, "ip", host) // an address is its own answer
	return slices.ContainsFunc(all, func(a netip.Addr) bool { return a.Unmap().IsUnspecified() })
}

// near reports whether an address is in a network of this computer: one that is
// never used on the Internet, or one that a network card is part of.
func near(a netip.Addr, own []netip.Prefix) bool {
	a = a.Unmap().WithZone("")
	return a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() || slices.ContainsFunc(own, func(p netip.Prefix) bool { return p.Contains(a) })
}

func ownNetworks() []netip.Prefix {
	all, _ := net.InterfaceAddrs() // without them the ranges above still count
	var own []netip.Prefix
	for _, a := range all {
		if p, err := netip.ParsePrefix(a.String()); err == nil {
			own = append(own, p.Masked())
		}
	}
	return own
}

// offline asks the system for a way to addresses that belong to nobody. Nothing
// is sent: to connect in this way only looks up the route.
func offline() bool {
	for _, a := range []string{"192.0.2.1:9", "[2001:db8::1]:9"} {
		if c, err := net.Dial("udp", a); err == nil {
			c.Close()
			return false
		}
	}
	return true
}

func (t *test) tell(phase string, percent int, mbps *float64) {
	p := Progress{Phase: phase, Percent: percent, Mbps: mbps, Bytes: t.total.Load()}
	if d := t.last.Load(); d > 0 {
		p.Ms = tidy(ms(time.Duration(d)))
	}
	t.report(p)
}

// load is what one direction gave.
type load struct {
	mbps, loaded *float64
	bytes        int64
}

// flow is one direction while it runs.
type flow struct {
	*lines
	moved    atomic.Int64
	answered atomic.Bool // the server accepted something
	largest  atomic.Int64
}

// busy fills the line in one direction with several connections, and goes on
// measuring the round trip on one of its own.
func (t *test) busy(ctx context.Context, phase string, from, to int, stream func(context.Context, *http.Client, *flow) (int, error)) (load, error) {
	p := t.plan
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	f := &flow{lines: &lines{sending: phase == Upload}}
	f.largest.Store(largestPush)
	began := time.Now()

	failures := make(chan error, p.streams)
	var all sync.WaitGroup
	for range p.streams {
		all.Add(1)
		go func() {
			defer all.Done()
			defer crash.Report()
			failures <- t.again(ctx, f, stream)
		}()
	}
	var trips []time.Duration
	all.Add(1)
	go func() {
		defer all.Done()
		defer crash.Report()
		trips = t.meanwhile(ctx, began.Add(p.skip))
	}()

	var first, last mark
	var failed error
	gone, over := 0, false
	tick := time.NewTicker(p.report)
	defer tick.Stop()
	for !over {
		select {
		case <-ctx.Done():
			over = true
		case err := <-failures:
			failed = err
			gone++
			over = gone == p.streams || errors.Is(err, ErrBusy)
			continue
		case <-tick.C:
		}
		now := mark{time.Now(), f.delivered()}
		if first.at.IsZero() && now.at.Sub(began) >= p.skip {
			first = now
		}
		last = now
		over = over || now.at.Sub(began) >= p.each || f.moved.Load() >= p.limit
		var sofar *float64
		if !first.at.IsZero() && last.at.Sub(first.at) >= p.enough/4 {
			sofar = tidy(Mbps(last.bytes-first.bytes, last.at.Sub(first.at)))
		}
		if ctx.Err() == nil {
			t.tell(phase, from+int(float64(to-from)*min(now.at.Sub(began).Seconds()/p.each.Seconds(), 1)), sofar)
		}
	}
	full := f.moved.Load() >= p.limit
	stop()
	all.Wait()

	out := load{bytes: last.bytes}
	if errors.Is(failed, ErrBusy) {
		return out, ErrBusy
	}
	if len(trips) >= fewLoaded {
		out.loaded = tidy(ms(median(trips)))
	}
	counted := last.at.Sub(first.at)
	switch {
	case gone == p.streams || !f.answered.Load():
		return out, ErrServer
	case first.at.IsZero() || counted < p.enough:
		if full {
			return out, ErrLimit
		}
		return out, ErrServer
	}
	if out.mbps = tidy(Mbps(last.bytes-first.bytes, counted)); out.mbps == nil {
		return out, ErrServer
	}
	return out, nil
}

// mark is how much had arrived at one moment.
type mark struct {
	at    time.Time
	bytes int64
}

// again goes on with a stream until the time is over. A server that fails three
// times in a row is left alone.
func (t *test) again(ctx context.Context, f *flow, stream func(context.Context, *http.Client, *flow) (int, error)) error {
	h := t.client(f.lines)
	defer h.CloseIdleConnections()
	for bad := 0; ; {
		worked, err := stream(ctx, h, f)
		switch {
		case ctx.Err() != nil:
			return nil
		case errors.Is(err, ErrBusy):
			return err
		case worked > 0:
			bad = 0
		}
		if bad++; bad == 3 {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(t.plan.report):
		}
	}
}

// meanwhile measures the round trip while the line is busy. Those from the slow
// start do not count.
func (t *test) meanwhile(ctx context.Context, from time.Time) (trips []time.Duration) {
	h := t.client(nil)
	defer h.CloseIdleConnections()
	for ctx.Err() == nil {
		began := time.Now()
		if d, reused, err := t.ping(ctx, h); err == nil && reused && !began.Before(from) {
			trips = append(trips, d)
		}
		select {
		case <-ctx.Done():
		case <-time.After(t.plan.gap - time.Since(began)):
		}
	}
	return trips
}

const (
	// onePull is what one download asks for. The server of the first kind uses
	// this size itself, and the other one takes up to a GiB.
	onePull = 25_000_000
	// LibreSpeed itself sends 20 MB at once. Many servers refuse more.
	largestPush  = 20_000_000
	smallestPush = 32 << 10
	pushTime     = 3 * time.Second // how long one upload should take
)

// pull downloads again and again until something goes wrong, and says how often
// it worked.
func (t *test) pull(ctx context.Context, h *http.Client, f *flow) (worked int, err error) {
	for ; ; worked++ {
		r, err := t.request(ctx, http.MethodGet, t.server.pull(onePull), nil, 0)
		if err != nil {
			return worked, err
		}
		resp, err := h.Do(r)
		if err != nil {
			return worked, ErrServer
		}
		if err := judge(resp.StatusCode); err != nil {
			resp.Body.Close()
			return worked, err
		}
		n, err := io.Copy(io.Discard, &counted{resp.Body, t, f})
		resp.Body.Close()
		if n > 0 {
			f.answered.Store(true)
		}
		if err != nil || n == 0 {
			return worked, ErrServer
		}
	}
}

// push uploads in the same way. It sends more at once the faster it goes: with
// large pieces a slow line would never hear whether the server took anything.
func (t *test) push(ctx context.Context, h *http.Client, f *flow) (worked int, err error) {
	for size := int64(smallestPush); ; {
		size = min(size, f.largest.Load())
		r, err := t.request(ctx, http.MethodPost, t.server.push(), &counted{&noise{left: size}, t, f}, size)
		if err != nil {
			return worked, err
		}
		began := time.Now()
		resp, err := h.Do(r)
		if err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
			resp.Body.Close()
			if err = judge(resp.StatusCode); err == nil {
				f.answered.Store(true)
				worked++
				// Between two pieces a connection waits for an answer. All of them must
				// not do that at the same moment, or the line stands still.
				faster := float64(pushTime) / float64(max(time.Since(began), time.Millisecond)) * (0.5 + rand.Float64())
				size = max(int64(float64(size)*min(faster, 8)), smallestPush)
				continue
			}
		}
		if errors.Is(err, ErrBusy) || size == smallestPush || ctx.Err() != nil {
			return worked, orServer(err)
		}
		// Many servers refuse large pieces. Some say so, and others hang up.
		f.largest.Store(max(size/4, smallestPush))
	}
}

func orServer(err error) error {
	if errors.Is(err, ErrBusy) {
		return err
	}
	return ErrServer
}

// counted counts what goes through it.
type counted struct {
	r io.Reader
	t *test
	f *flow
}

func (c *counted) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	c.f.moved.Add(int64(n))
	c.t.total.Add(int64(n))
	return n, err
}

// noise is something nobody can make smaller on the way. It is the same MiB
// again and again.
type noise struct{ left int64 }

var block = sync.OnceValue(func() []byte {
	b := make([]byte, mib)
	_, _ = crand.Read(b)
	return b
})

// piece is how much is handed over at once. What is on its way inside this
// program counts as sent, so it should be little.
const piece = 8 << 10

func (n *noise) Read(b []byte) (int, error) {
	if n.left == 0 {
		return 0, io.EOF
	}
	all := block()
	at := n.left % int64(len(all))
	size := copy(b[:min(int64(len(b)), n.left, piece)], all[at:])
	n.left -= int64(size)
	return size, nil
}
