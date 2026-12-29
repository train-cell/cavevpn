// Package verify asks a service the person chose which public address it sees.
// It is one request without any state: whether it may be asked, and what the
// answer means, is decided by the engine.
package verify

import (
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
)

// ErrUnreachable means there was no usable answer. It says nothing about the
// address.
var ErrUnreachable = errors.New("the address service did not answer")

const maxAnswer = 1024

// Client asks for the address. The zero value trusts the certificates of the
// system.
type Client struct {
	Roots *x509.CertPool
	// Resolver finds the address of the service. nil uses the system, which
	// asks through the tunnel once it is set up.
	Resolver *net.Resolver
}

// ValidURL accepts what a person may enter: HTTPS, a host, and nothing that
// carries a name or a password.
func ValidURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && len(s) <= 500 && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Fragment == ""
}

// Address asks over one IP family. An answer over IPv4 proves nothing about
// IPv6, so each family needs its own question.
func (c Client) Address(ctx context.Context, address string, v4 bool) (netip.Addr, error) {
	if !ValidURL(address) {
		return netip.Addr{}, ErrUnreachable
	}
	network := "tcp6"
	if v4 {
		network = "tcp4"
	}
	d := net.Dialer{Resolver: c.Resolver}
	t := &http.Transport{
		// No proxy: the question must take the same way as other traffic.
		DialContext:         func(ctx context.Context, _, addr string) (net.Conn, error) { return d.DialContext(ctx, network, addr) },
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
