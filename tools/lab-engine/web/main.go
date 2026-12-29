// Command web plays services on the pretend Internet of the lab.
//
//	web doh ADDRESS CERT KEY ANSWER   DNS over HTTPS that gives every name one address
//	web address ADDRESS CERT KEY FILE tells everybody their address. FILE holds an
//	                                  IPv4 address to name in its place, or "silent"
//	web speed ADDRESS CERT KEY        the server of a speed test, as LibreSpeed has it.
//	                                  It prints the address of everybody who asks.
//	web video ADDRESS                 a film service that refuses everybody
//	web portal ADDRESS                the sign-in page of a hotel. It prints the
//	                                  address of everybody who signs in.
package main

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	switch {
	case len(args) == 5 && args[0] == "doh":
		to, err := netip.ParseAddr(args[4])
		if err != nil {
			return err
		}
		return serve(args[1], doh(to)).ListenAndServeTLS(args[2], args[3])
	case len(args) == 5 && args[0] == "address":
		return serve(args[1], address(args[4])).ListenAndServeTLS(args[2], args[3])
	case len(args) == 4 && args[0] == "speed":
		return serve(args[1], speed).ListenAndServeTLS(args[2], args[3])
	case len(args) == 2 && args[0] == "video":
		return serve(args[1], func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "This film is not available through a VPN.", http.StatusForbidden)
		}).ListenAndServe()
	case len(args) == 2 && args[0] == "portal":
		return serve(args[1], portal).ListenAndServe()
	}
	return errors.New("usage: web doh ADDRESS CERT KEY ANSWER | address ADDRESS CERT KEY FILE | speed ADDRESS CERT KEY | video ADDRESS | portal ADDRESS")
}

func serve(address string, h http.HandlerFunc) *http.Server {
	return &http.Server{Addr: address, Handler: h, ReadHeaderTimeout: 5 * time.Second}
}

func address(file string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b, _ := os.ReadFile(file)
		from, err := netip.ParseAddrPort(r.RemoteAddr)
		says := strings.TrimSpace(string(b))
		switch {
		case err != nil || says == "silent":
			http.Error(w, "not now", http.StatusServiceUnavailable)
		case says != "" && from.Addr().Unmap().Is4():
			fmt.Fprintln(w, says)
		default:
			fmt.Fprintln(w, from.Addr().Unmap())
		}
	}
}

// speed gives and takes as much as it is asked to, and nothing else.
func speed(w http.ResponseWriter, r *http.Request) {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	fmt.Println(host)
	switch r.URL.Path {
	case "/backend/garbage.php":
		n, err := strconv.Atoi(r.URL.Query().Get("ckSize"))
		if err != nil || n < 1 || n > 1024 {
			http.Error(w, "how much?", http.StatusBadRequest)
			return
		}
		b := make([]byte, 1<<20)
		_, _ = rand.Read(b)
		for range n {
			if _, err := w.Write(b); err != nil {
				return
			}
		}
	case "/backend/empty.php":
		_, _ = io.Copy(io.Discard, r.Body)
	default:
		http.NotFound(w, r)
	}
}

func doh(to netip.Addr) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(io.LimitReader(r.Body, 4096))
		if r.Method == http.MethodGet {
			b, err = base64.RawURLEncoding.DecodeString(r.URL.Query().Get("dns"))
		}
		var m dnsmessage.Message
		if err != nil || m.Unpack(b) != nil || len(m.Questions) != 1 {
			http.Error(w, "not a question", http.StatusBadRequest)
			return
		}
		m.Response, m.Additionals = true, nil
		if q := m.Questions[0]; q.Type == dnsmessage.TypeA {
			m.Answers = []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: q.Name, Class: q.Class, TTL: 60}, Body: &dnsmessage.AResource{A: to.As4()}}}
		}
		if b, err = m.Pack(); err != nil {
			http.Error(w, "no answer", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/dns-message")
		_, _ = w.Write(b)
		fmt.Println(m.Questions[0].Name)
	}
}

// portal sends everybody to the sign-in page, whatever they asked for.
func portal(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/hotel" && r.Method == http.MethodPost:
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		fmt.Println(host)
		fmt.Fprintln(w, "Welcome.")
	case r.URL.Path == "/hotel":
		fmt.Fprintln(w, "Sign in to use the network of the hotel.")
	default:
		http.Redirect(w, r, "http://10.81.10.254:8080/hotel", http.StatusFound)
	}
}
