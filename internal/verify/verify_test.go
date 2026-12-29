package verify

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

func TestAddress(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "203.0.113.7") }))
	defer plain.Close()
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json":
			fmt.Fprint(w, `{"ip":"203.0.113.7","family":"v4","tls":true}`)
		case "/text":
			fmt.Fprint(w, "203.0.113.7\n")
		case "/mapped":
			fmt.Fprint(w, "::ffff:203.0.113.7")
		case "/v6":
			fmt.Fprint(w, "2001:db8::7")
		case "/away":
			http.Redirect(w, r, "/text", http.StatusFound)
		case "/plain":
			http.Redirect(w, r, plain.URL, http.StatusFound)
		case "/page":
			fmt.Fprint(w, "<html>203.0.113.7</html>")
		case "/long":
			fmt.Fprint(w, "203.0.113.7"+strings.Repeat(" ", 2000))
		case "/slow":
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
		default:
			http.Error(w, "203.0.113.7", http.StatusForbidden)
		}
	}))
	s.StartTLS()
	defer s.Close()
	pool := x509.NewCertPool()
	pool.AddCert(s.Certificate())
	c := Client{Roots: pool}
	for path, ok := range map[string]bool{"/json": true, "/text": true, "/mapped": true, "/v6": false, "/away": false, "/plain": false, "/page": false, "/long": false, "/error": false} {
		a, err := c.Address(context.Background(), s.URL+path, true, nil)
		if ok && (err != nil || a.String() != "203.0.113.7") || !ok && !errors.Is(err, ErrUnreachable) {
			t.Errorf("%s: %v %v", path, a, err)
		}
	}
	// The server has no IPv6 address, so IPv6 stays without an answer.
	if _, err := c.Address(context.Background(), s.URL+"/v6", false, nil); !errors.Is(err, ErrUnreachable) {
		t.Errorf("IPv6: %v", err)
	}
	if _, err := (Client{}).Address(context.Background(), s.URL+"/text", true, nil); !errors.Is(err, ErrUnreachable) {
		t.Errorf("unknown certificate: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := c.Address(ctx, s.URL+"/slow", true, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("slow: %v", err)
	}
	for _, u := range []string{"", "http://a.example/", "https://", "https://user:pw@a.example/", "file:///etc/passwd", "https://a.example/#x", "https://a.example/" + strings.Repeat("x", 600)} {
		if ValidURL(u) {
			t.Errorf("%.40q was accepted", u)
		}
	}
}

// nameServer gives every name one address and counts the questions. Without an
// address it says nothing.
func nameServer(t *testing.T, to netip.Addr) (port uint16, asked *atomic.Int64) {
	t.Helper()
	c, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.MustParseAddrPort("127.0.0.1:0")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	asked = new(atomic.Int64)
	go func() {
		b := make([]byte, 1500)
		for {
			n, who, err := c.ReadFromUDPAddrPort(b)
			if err != nil {
				return
			}
			var m dnsmessage.Message
			if m.Unpack(b[:n]) != nil || len(m.Questions) != 1 {
				continue
			}
			asked.Add(1)
			if !to.IsValid() {
				continue
			}
			m.Response, m.Additionals = true, nil
			if q := m.Questions[0]; q.Type == dnsmessage.TypeA {
				m.Answers = []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: q.Name, Class: q.Class, TTL: 60}, Body: &dnsmessage.AResource{A: to.As4()}}}
			}
			out, _ := m.Pack()
			_, _ = c.WriteToUDPAddrPort(out, who)
		}
	}()
	return c.LocalAddr().(*net.UDPAddr).AddrPort().Port(), asked
}

// The name of the service is looked up at the name servers of the connection.
// The system is not asked, because it may have to wait together with all
// applications.
func TestAddressAsksTheNameServersOfTheConnection(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "203.0.113.7") }))
	defer s.Close()
	pool := x509.NewCertPool()
	pool.AddCert(s.Certificate())
	_, port, _ := net.SplitHostPort(s.Listener.Addr().String())
	// The certificate of the test server is for this name too. The name really
	// exists, so the system would lead somewhere else.
	url, here := "https://example.com:"+port+"/", netip.MustParseAddr("127.0.0.1")
	good, asked := nameServer(t, here)
	if a, err := (Client{Roots: pool, port: good}).Address(context.Background(), url, true, []netip.Addr{here}); err != nil || a.String() != "203.0.113.7" || asked.Load() == 0 {
		t.Errorf("%v %v after %d questions", a, err, asked.Load())
	}
	if _, err := (Client{Roots: pool, port: good}).Address(context.Background(), url, false, []netip.Addr{here}); !errors.Is(err, ErrUnreachable) {
		t.Errorf("a name without an IPv6 address: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	silent, heard := nameServer(t, netip.Addr{})
	if a, err := (Client{Roots: pool, port: silent}).Address(ctx, url, true, []netip.Addr{here}); err == nil || heard.Load() == 0 {
		t.Errorf("a silent name server: %v %v", a, err)
	}
}
