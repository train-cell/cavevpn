package relay

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// Verdict is what a visit to a DNS provider showed.
type Verdict int

const (
	Unreachable Verdict = iota
	Untrusted           // somebody answers there without the right certificate
	Trusted             // it is the right one, and its answer is late or does not come
	Answers             // it is the right one and answers at once
)

const (
	lookRole  = "look"
	lookLimit = 3 * time.Second
	// atOnce covers the three round trips of a new connection on a line in good
	// order. Whoever needs longer may be too slow for the resolver as well, and
	// then nothing is known about the answers it gets.
	atOnce   = 500 * time.Millisecond
	codeBase = 20 // lower exit codes have other meanings
)

// Look connects to a provider the way the resolver does and says what is there.
// A process of the resolver's account does it, because the guard lets nobody
// else reach a DNS provider through the tunnel, not even the agent.
func Look(ctx context.Context, o Options, name, bundle string, at []netip.AddrPort) Verdict {
	ctx, cancel := context.WithTimeout(ctx, lookLimit+time.Second)
	defer cancel()
	args := append(append([]string(nil), o.Command[1:]...), lookRole, "name="+name, "ca="+bundle)
	for _, a := range at {
		args = append(args, "at="+a.String())
	}
	cmd := exec.CommandContext(ctx, o.Command[0], args...)
	cmd.Env, cmd.Dir = quietly, rootDir
	if restrict(cmd, o.Account) != nil {
		return Unreachable
	}
	var exit *exec.ExitError
	if err := cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() < codeBase || exit.ExitCode() > codeBase+int(Answers) {
		return Unreachable
	}
	return Verdict(exit.ExitCode() - codeBase)
}

func look(args []string) Verdict {
	conf := &tls.Config{MinVersion: tls.VersionTLS12}
	var at []string
	for _, a := range args {
		switch kind, v, _ := strings.Cut(a, "="); {
		case kind == "name":
			conf.ServerName = v
		case kind == "ca" && v != "":
			conf.RootCAs = x509.NewCertPool() // without a readable list nobody is trusted
			if b, err := os.ReadFile(v); err == nil {
				conf.RootCAs.AppendCertsFromPEM(b)
			}
		case kind == "at":
			at = append(at, v)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), lookLimit)
	defer cancel()
	seen := make(chan Verdict, len(at))
	for _, a := range at {
		go func() {
			began := time.Now()
			d := tls.Dialer{Config: conf}
			conn, err := d.DialContext(ctx, "tcp", a)
			var cert *tls.CertificateVerificationError
			switch {
			case err == nil:
				if answers(ctx, conn) && time.Since(began) < atOnce {
					seen <- Answers
				} else {
					seen <- Trusted
				}
				_ = conn.Close()
			case errors.As(err, &cert):
				seen <- Untrusted
			default:
				seen <- Unreachable
			}
		}()
	}
	best := Unreachable
	for range at {
		if best = max(best, <-seen); best == Answers {
			break // the others cannot change that
		}
	}
	return best
}

// answers asks for the start of the root zone, which every resolver knows.
func answers(ctx context.Context, c net.Conn) bool {
	const id = 1
	m := dnsmessage.Message{Header: dnsmessage.Header{ID: id, RecursionDesired: true},
		Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName("."), Type: dnsmessage.TypeSOA, Class: dnsmessage.ClassINET}}}
	q, err := m.Pack()
	if err != nil {
		return false
	}
	if t, ok := ctx.Deadline(); ok {
		_ = c.SetDeadline(t)
	}
	if _, err := c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(q))), q...)); err != nil {
		return false
	}
	var size [2]byte
	if _, err := io.ReadFull(c, size[:]); err != nil {
		return false
	}
	b := make([]byte, binary.BigEndian.Uint16(size[:]))
	if _, err := io.ReadFull(c, b); err != nil {
		return false
	}
	var p dnsmessage.Parser
	h, err := p.Start(b)
	return err == nil && h.Response && h.ID == id
}
