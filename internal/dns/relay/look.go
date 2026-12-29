package relay

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Verdict is what a visit to a DNS provider showed.
type Verdict int

const (
	Unreachable Verdict = iota
	Untrusted           // somebody answers there without the right certificate
	Trusted
)

const (
	lookRole  = "look"
	lookLimit = 3 * time.Second
	codeBase  = 20 // lower exit codes have other meanings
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
	if err := cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() < codeBase || exit.ExitCode() > codeBase+int(Trusted) {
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
			d := tls.Dialer{Config: conf}
			conn, err := d.DialContext(ctx, "tcp", a)
			var cert *tls.CertificateVerificationError
			switch {
			case err == nil:
				_ = conn.Close()
				seen <- Trusted
			case errors.As(err, &cert):
				seen <- Untrusted
			default:
				seen <- Unreachable
			}
		}()
	}
	best := Unreachable
	for range at {
		best = max(best, <-seen)
	}
	return best
}
