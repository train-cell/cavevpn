package verify

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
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
		a, err := c.Address(context.Background(), s.URL+path, true)
		if ok && (err != nil || a.String() != "203.0.113.7") || !ok && !errors.Is(err, ErrUnreachable) {
			t.Errorf("%s: %v %v", path, a, err)
		}
	}
	// The server has no IPv6 address, so IPv6 stays without an answer.
	if _, err := c.Address(context.Background(), s.URL+"/v6", false); !errors.Is(err, ErrUnreachable) {
		t.Errorf("IPv6: %v", err)
	}
	if _, err := (Client{}).Address(context.Background(), s.URL+"/text", true); !errors.Is(err, ErrUnreachable) {
		t.Errorf("unknown certificate: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := c.Address(ctx, s.URL+"/slow", true); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("slow: %v", err)
	}
	for _, u := range []string{"", "http://a.example/", "https://", "https://user:pw@a.example/", "file:///etc/passwd", "https://a.example/#x", "https://a.example/" + strings.Repeat("x", 600)} {
		if ValidURL(u) {
			t.Errorf("%.40q was accepted", u)
		}
	}
}
