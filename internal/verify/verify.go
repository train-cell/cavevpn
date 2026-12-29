// Package verify asks a service the person chose which public address it sees.
// It is one request without any state: whether it may be asked, and what the
// answer means, is decided by the engine.
package verify

import (
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/train-cell/cavevpn/internal/dns"
)

// ErrUnreachable means there was no usable answer. It says nothing about the
// address.
var ErrUnreachable = errors.New("the address service did not answer")

const (
	maxAnswer = 1024
	nameLimit = 3 * time.Second // for one name server
)

// Client asks for the address. The zero value trusts the certificates of the
// system.
type Client struct {
	Roots *x509.CertPool
	port  uint16 // of the name servers, for tests
}

// ValidURL accepts what a person may enter: HTTPS, a host, and nothing that
// carries a name or a password.
func ValidURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && len(s) <= 500 && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Fragment == ""
}

// Address asks over one IP family. An answer over IPv4 proves nothing about
// IPv6, so each family needs its own question.
//
// names are the name servers of the connection. They are asked from here and not
// through the system: while applications have to wait, so does the program that
// looks up names for them, and then nobody could ever see the right address
// again. Without any the system is asked.
func (c Client) Address(ctx context.Context, address string, v4 bool, names []netip.Addr) (netip.Addr, error) {
	if !ValidURL(address) {
		return netip.Addr{}, ErrUnreachable
	}
	network := "tcp6"
	if v4 {
		network = "tcp4"
	}
	t := &http.Transport{
		// No proxy: the question must take the same way as other traffic.
		DialContext:         func(ctx context.Context, _, addr string) (net.Conn, error) { return c.dial(ctx, network, addr, names) },
		TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: c.Roots},
		TLSHandshakeTimeout: 5 * time.Second,
		DisableKeepAlives:   true, // an old connection could still use the old way out
		DisableCompression:  true,
		ForceAttemptHTTP2:   true,
	}
	defer t.CloseIdleConnections()
	h := http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return ErrUnreachable }}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return netip.Addr{}, ErrUnreachable
	}
	r.Header.Set("User-Agent", "address-check")
	r.Header.Set("Accept", "application/json, text/plain")
	resp, err := h.Do(r)
	if err != nil {
		if ctx.Err() != nil {
			return netip.Addr{}, ctx.Err()
		}
		return netip.Addr{}, ErrUnreachable
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	if err != nil || resp.StatusCode != http.StatusOK || len(b) > maxAnswer {
		return netip.Addr{}, ErrUnreachable
	}
	return parse(b, v4)
}

func (c Client) dial(ctx context.Context, network, addr string, names []netip.Addr) (net.Conn, error) {
	var d net.Dialer
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if _, err := netip.ParseAddr(host); err == nil || len(names) == 0 {
		return d.DialContext(ctx, network, addr)
	}
	kind := dnsmessage.TypeAAAA
	if network == "tcp4" {
		kind = dnsmessage.TypeA
	}
	err = ErrUnreachable
	for _, server := range names {
		// One server that says nothing must not use up all the time.
		sctx, cancel := context.WithTimeout(ctx, nameLimit)
		r, rerr := dns.Exchange(sctx, "udp", netip.AddrPortFrom(server, cmp.Or(c.port, 53)), strings.TrimSuffix(host, "."), kind)
		cancel()
		if rerr != nil || len(r.Addrs) == 0 {
			continue
		}
		for _, a := range r.Addrs {
			conn, derr := d.DialContext(ctx, network, net.JoinHostPort(a.String(), port))
			if derr == nil {
				return conn, nil
			}
			err = derr
		}
		return nil, err
	}
	return nil, err
}

// parse reads {"ip": "…"} or a bare address. The family must be the one that
// was asked for: anything else means a proxy answered.
func parse(b []byte, v4 bool) (netip.Addr, error) {
	text := strings.TrimSpace(string(b))
	var o struct {
		IP string `json:"ip"`
	}
	if strings.HasPrefix(text, "{") {
		if json.Unmarshal(b, &o) != nil {
			return netip.Addr{}, ErrUnreachable
		}
		text = o.IP
	}
	a, err := netip.ParseAddr(text)
	if err != nil || a.Zone() != "" || a.Unmap().Is4() != v4 {
		return netip.Addr{}, ErrUnreachable
	}
	return a.Unmap(), nil
}
