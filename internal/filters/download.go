package filters

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/train-cell/cavevpn/internal/dns"
)

// Reasons a list was not replaced. They are stored and shown.
const (
	ReasonUnreachable = "LIST_UNREACHABLE"
	ReasonUntrusted   = "LIST_UNTRUSTED"
	ReasonRedirected  = "LIST_REDIRECTED"
	ReasonTooLarge    = "LIST_TOO_LARGE"
	ReasonBroken      = "LIST_BROKEN"
	ReasonIncomplete  = "LIST_INCOMPLETE"
	ReasonShrunk      = "LIST_SHRUNK"
	ReasonChecksum    = "LIST_CHECKSUM"
	ReasonStorage     = "LIST_NOT_SAVED"
)

// Error is a failed download. It never contains text from the server.
type Error struct{ Reason string }

func (e *Error) Error() string { return e.Reason }

func fail(reason string) error { return &Error{reason} }

// Downloader gets lists over HTTPS. The zero value is right for the product.
type Downloader struct {
	roots *x509.CertPool // tests have their own
	local bool           // tests use a server on this computer
}

var errRedirect = errors.New("redirect to another host")
var errAddress = errors.New("address is not public")

func (d *Downloader) client() *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		// Checked after the name was resolved, so a name that points into the
		// home network does not get through.
		ap, err := netip.ParseAddrPort(address)
		if err != nil || !d.local && !public(ap.Addr()) {
			return errAddress
		}
		return nil
	}}
	return &http.Client{
		Timeout: 5 * time.Minute,
		Transport: &http.Transport{
			DialContext:           dialer.DialContext,
			TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: d.roots},
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 20 * time.Second,
			ForceAttemptHTTP2:     true,
			DisableCompression:    true, // sizes are then what they seem
			DisableKeepAlives:     true,
		},
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) > 2 || r.URL.Scheme != "https" || r.URL.Host != via[0].URL.Host {
				return errRedirect
			}
			return nil
		},
	}
}

var notPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"), netip.MustParsePrefix("2002::/16"),
}

func public(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() {
		return false
	}
	for _, p := range notPublic {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

func (d *Downloader) get(ctx context.Context, c *http.Client, address, etag string) (*http.Response, error) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return nil, fail(ReasonRedirected)
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, fail(ReasonUnreachable)
	}
	// Says what it is and not whose computer it runs on.
	r.Header.Set("User-Agent", "dns-list-updater")
	r.Header.Set("Accept-Encoding", "identity")
	if etag != "" {
		r.Header.Set("If-None-Match", etag)
	}
	resp, err := c.Do(r)
	if err != nil {
		var cert *tls.CertificateVerificationError
		switch {
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case errors.Is(err, errRedirect):
			return nil, fail(ReasonRedirected)
		case errors.As(err, &cert):
			return nil, fail(ReasonUntrusted)
		}
		return nil, fail(ReasonUnreachable)
	}
	if resp.StatusCode == http.StatusNotModified && etag != "" {
		return resp, nil
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fail(ReasonUnreachable)
	}
	if e := resp.Header.Get("Content-Encoding"); e != "" && e != "identity" {
		resp.Body.Close()
		return nil, fail(ReasonBroken)
	}
	return resp, nil
}

// List is a parsed list that is ready to use.
type List struct {
	Index   *dns.Index
	Entries int
	Version string
	Hash    string // of the file as it came
	ETag    string
	// Placeholder means the list names only addresses that cannot exist.
	Placeholder bool
}

// Download gets and checks a list. It returns nil without an error when the
// list did not change since etag.
func (d *Downloader) Download(ctx context.Context, s Source, etag string, now time.Time) (*List, error) {
	c := d.client()
	resp, err := d.get(ctx, c, s.URL, etag)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		return nil, nil
	}
	if resp.ContentLength > s.MaxBytes {
		return nil, fail(ReasonTooLarge)
	}
	l, err := read(io.LimitReader(resp.Body, s.MaxBytes+1), s, s.MaxBytes)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	if s.SumURL != "" {
		sum, err := d.sum(ctx, c, s.SumURL)
		if err != nil {
			return nil, err
		}
		if sum != l.Hash {
			return nil, fail(ReasonChecksum)
		}
	}
	if len(resp.Header.Get("ETag")) < 200 {
		l.ETag = resp.Header.Get("ETag")
	}
	if l.Version == "" {
		at := now
		if t, err := http.ParseTime(resp.Header.Get("Last-Modified")); err == nil && t.Before(now) {
			at = t
		}
		l.Version = at.UTC().Format("2006.01.02")
	}
	return l, nil
}

func (d *Downloader) sum(ctx context.Context, c *http.Client, address string) (string, error) {
	resp, err := d.get(ctx, c, address, "")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	line, _ := bufio.NewReader(io.LimitReader(resp.Body, 512)).ReadString('\n')
	f := strings.Fields(line)
	if len(f) == 0 || len(f[0]) != 2*sha256.Size {
		return "", fail(ReasonChecksum)
	}
	return strings.ToLower(f[0]), nil
}

type counter struct {
	r io.Reader
	n int64
}

func (c *counter) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	c.n += int64(n)
	return n, err
}

// read parses a list while it arrives. The file itself is never kept.
func read(r io.Reader, s Source, limit int64) (*List, error) {
	h := sha256.New()
	c := &counter{r: io.TeeReader(r, h)}
	var b dns.Builder
	st, err := dns.Parse(c, dns.ParseOptions{Format: s.Format, Below: s.below()}, &b)
	switch {
	case c.n > limit || errors.Is(err, dns.ErrListTooLarge):
		return nil, fail(ReasonTooLarge)
	case errors.Is(err, dns.ErrListShort):
		return nil, fail(ReasonIncomplete)
	case errors.Is(err, dns.ErrListEmpty), errors.Is(err, dns.ErrListBroken):
		return nil, fail(ReasonBroken)
	case err != nil:
		return nil, fail(ReasonIncomplete)
	}
	x := b.Build()
	l := &List{Index: x, Entries: st.Rules, Version: st.Version, Hash: hex.EncodeToString(h.Sum(nil)), Placeholder: true}
	x.Each(nil, func(name string, _ bool) {
		l.Placeholder = l.Placeholder && strings.HasSuffix(name, ".invalid")
	})
	return l, nil
}
