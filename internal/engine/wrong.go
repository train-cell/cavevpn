package engine

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/netip"
	"slices"

	"github.com/train-cell/cavevpn/internal/platform"
)

// Silence takes no wrong answer back. Whoever could give the right one may be
// kept from doing that, so a question that was answered wrongly stays answered
// wrongly until the right answer comes to the same question. Everything that
// asks gets its answers through the two functions here, and nobody else decides
// what no answer means.

// question names what the address service is asked about an exit: this way out
// with its key, this family, this address as the right answer. The gateway
// module asks the same way. It goes to the journal, so it is a digest that tells
// a reader nothing. Without an expected address there is no wrong answer and no
// question.
func (e *Engine) question(l *link, family string) string {
	want := l.expect.of(family)
	if !want.IsValid() || l.plan.Tunnel == nil {
		return ""
	}
	h := hmac.New(sha256.New, e.hashKey)
	fmt.Fprintf(h, "address\x00%s\x00%s\x00%x\x00%s\x00%s", l.exit, val(l.profile.GatewayID), l.plan.Tunnel.PublicKey, family, want)
	return hex.EncodeToString(h.Sum(nil)[:16])
}

func (a addresses) of(family string) netip.Addr {
	if family == "ipv4" {
		return a.v4
	}
	return a.v6
}

// seenWrong reports whether an exit was last seen at a wrong address. That also
// counts after a restart of the agent or of the computer.
func (e *Engine) seenWrong(l *link) bool {
	return e.jn() != nil && slices.ContainsFunc(l.families, func(family string) bool {
		q := e.question(l, family)
		return q != "" && e.jn().Wrong(q)
	})
}

// judged turns what the service said into a status. Each family is a question of
// its own: a right IPv6 address says nothing about IPv4.
func (e *Engine) judged(l *link, a addresses) addresses {
	a.status, a.old = ipVerified, true
	if !a.v4.IsValid() && !a.v6.IsValid() {
		a.status = ipUnreachable
	}
	wrong := false
	for _, family := range l.families {
		got, want := a.of(family), l.expect.of(family)
		q := e.question(l, family)
		switch {
		case !got.IsValid(): // nothing was said
			wrong = wrong || q != "" && e.jn().Wrong(q)
		case q == "":
			a.status = ipObserved
		case got == want:
			e.jn().SetRight(q)
		default:
			// Without space on the disk it still counts until this process ends.
			_ = e.jn().SetWrong(q)
			wrong, a.old = true, false
		}
	}
	if wrong {
		a.status = ipMismatch
	}
	a.old = a.old && wrong
	return a
}

// names is what the last wrong answers about names were. There are two
// questions, and a right answer to one says nothing about the other. They only
// have to be right again before a connection can go on, so this is not needed
// after a restart: no connection is made without the right answers.
type names struct {
	system bool   // this computer sends its names somewhere else
	answer string // what is wrong with the answers themselves
}

// lies are findings that only an answer can lead to. A server that is asked in
// vain and a program that does not run are no answers.
var lies = []string{"FILTER_NOT_WORKING", "DNS_PROVIDER_UNTRUSTED", "DNSSEC_FAILED"}

// wrong is the finding that still counts, or "".
func (n names) wrong() string {
	if n.system {
		return "DNS_NOT_MANAGED"
	}
	return n.answer
}

// heard puts together what a check found out about names. where is what the
// system says about itself, err how our own question ended.
func (e *Engine) heard(where platform.Finding, err error) platform.Finding {
	n, detail := &e.co.names, ""
	if err != nil {
		detail = dnsDetail(err)
	}
	unseen := where.Status != failed && where.Status != pass && where.Status != unsupported
	switch {
	case unseen:
	case where.ReasonCode == "DNS_NOT_MANAGED":
		n.system = true
	default:
		n.system = false
	}
	switch {
	case err == nil:
		n.answer = ""
	case slices.Contains(lies, detail):
		n.answer = detail
	}
	switch wrong := n.wrong(); {
	case wrong != "" && (e.co.cur != nil || where.ReasonCode == wrong || detail == wrong):
		return platform.Finding{Status: failed, ReasonCode: wrong}
	case err != nil:
		return platform.Finding{Status: failed, ReasonCode: detail}
	case unseen:
		return platform.Finding{Status: unknown, ReasonCode: where.ReasonCode}
	case where.Status == unsupported:
		return where
	}
	return platform.Finding{Status: pass}
}
