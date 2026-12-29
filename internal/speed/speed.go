// Package speed measures how fast a line is, with a server that a person chose.
//
// It asks like any other program of the computer: through the system, without a
// proxy, and never around a tunnel. Which way that was, and whether it stayed
// the same, is known by the engine and not here.
package speed

import (
	"context"
	"crypto/x509"
	"errors"
	"math"
	"math/rand/v2"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Kinds of servers. They differ in the paths and in nothing else.
const (
	Cloudflare = "cloudflare"
	LibreSpeed = "librespeed"

	// CloudflareURL is the only address of its kind.
	CloudflareURL = "https://speed.cloudflare.com"
)

// Phases of a test, in this order.
const (
	Latency  = "latency"
	Download = "download"
	Upload   = "upload"
)

var (
	// ErrServer means the server did not do its part. What exactly went wrong
	// may name addresses, so it stays here.
	ErrServer = errors.New("the server did not answer as it should")
	// ErrBusy means the server asked for fewer questions.
	ErrBusy = errors.New("the server takes no more requests")
	// ErrOffline means this computer has no way to anybody.
	ErrOffline = errors.New("there is no network")
	// ErrLimit means the data was used up before enough of it counted.
	ErrLimit = errors.New("the data ran out before enough was measured")
	// ErrNear means the server is in a network of this computer.
	ErrNear = errors.New("the server is in a network of this computer")
)

// Server is what a person chose.
type Server struct {
	Kind, URL string
	// Far refuses an address in a network of this computer. The number would be
	// the one of that network, and not of the line to the Internet.
	Far bool
}

// Valid accepts HTTPS and nothing that carries a name, a password or a question.
func (s Server) Valid() bool {
	if s.Kind == Cloudflare {
		return s.URL == CloudflareURL
	}
	u, err := url.Parse(s.URL)
	return s.Kind == LibreSpeed && err == nil && len(s.URL) <= 500 && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && !u.ForceQuery && u.Fragment == "" && !strings.HasSuffix(s.URL, "#")
}

// Host is the name to show, without the path.
func (s Server) Host() string {
	u, err := url.Parse(s.URL)
	if err != nil {
		return ""
	}
	return u.Host
}

const mib = 1 << 20

// pull is where bytes come from. LibreSpeed counts in MiB and sends at least one.
func (s Server) pull(bytes int) string {
	if s.Kind == Cloudflare {
		return s.URL + "/__down?bytes=" + strconv.Itoa(bytes)
	}
	return s.folder() + "/garbage.php?ckSize=" + strconv.Itoa(max(bytes/mib, 1)) + "&" + fresh()
}

// push is where bytes go to.
func (s Server) push() string {
	if s.Kind == Cloudflare {
		return s.URL + "/__up"
	}
	return s.folder() + "/empty.php?" + fresh()
}

// small is the smallest answer the server has.
func (s Server) small() string {
	if s.Kind == Cloudflare {
		return s.pull(0)
	}
	return s.push()
}

func (s Server) folder() string { return strings.TrimRight(s.URL, "/") }

// fresh keeps something in between from answering out of its memory.
func fresh() string { return "r=" + strconv.FormatUint(rand.Uint64(), 36) }

// Progress is how far a test is.
type Progress struct {
	Phase   string
	Percent int
	Mbps    *float64 // in this phase so far
	Ms      *float64 // the last round trip
	Bytes   int64
}

// Numbers are the results. What could not be measured is nil and has a reason.
type Numbers struct {
	Down, Up             *float64 // Mbps
	Idle, Jitter         *float64 // ms
	DownLoaded, UpLoaded *float64 // ms, while the line was busy
	Received, Sent       int64    // what arrived, also while it did not count yet
	Why                  error    // of the first number that is missing
}

// Kept is one result in the archive. Only the service can read the data.
type Kept struct {
	At   time.Time
	Data []byte
}

// Client measures. The zero value trusts the certificates of the system.
type Client struct {
	Roots *x509.CertPool
	plan  plan
	dial  func(ctx context.Context, network, addr string) (net.Conn, error) // for tests
}

// plan is how long and how much.
type plan struct {
	pings   int
	streams int
	each    time.Duration // one direction
	skip    time.Duration // the slow start at its beginning
	enough  time.Duration // what has to count at least
	limit   int64         // bytes in one direction
	gap     time.Duration // between two round trips while the line is busy
	report  time.Duration
}

var usual = plan{pings: 20, streams: 6, each: 10 * time.Second, skip: 2 * time.Second, enough: time.Second, limit: 500_000_000, gap: 250 * time.Millisecond, report: 200 * time.Millisecond}

const (
	pingLimit = 5 * time.Second
	fewPings  = 5 // of the ones on a quiet line; fewer are chance
	fewLoaded = 3
)

// Run measures the round trip, then the download, then the upload. report hears
// how it goes, at most five times a second and from one goroutine. An error means
// that
// there is no result: one of those above, or the one of ctx.
func (c Client) Run(ctx context.Context, s Server, report func(Progress)) (Numbers, error) {
	t := &test{Client: c, server: s, report: report}
	if t.plan == (plan{}) {
		t.plan = usual
	}
	return t.run(ctx)
}

// Mbps are millions of bits in a second.
func Mbps(bytes int64, d time.Duration) float64 {
	return 8 * float64(bytes) / d.Seconds() / 1e6
}

// tidy keeps four digits. More would be a promise nobody can keep, and a fixed
// number of decimals would turn a very slow line into zero.
func tidy(v float64) *float64 {
	if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	scale := math.Pow(10, 3-math.Floor(math.Log10(v)))
	v = math.Round(v*scale) / scale
	return &v
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

func median(d []time.Duration) time.Duration {
	s := slices.Sorted(slices.Values(d))
	n := len(s)
	return (s[(n-1)/2] + s[n/2]) / 2
}

// jitter is the mean difference between one round trip and the next.
func jitter(d []time.Duration) time.Duration {
	var sum time.Duration
	for i := 1; i < len(d); i++ {
		sum += (d[i] - d[i-1]).Abs()
	}
	return sum / time.Duration(len(d)-1)
}
