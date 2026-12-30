package engine

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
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
	if l.plan.Tunnel == nil {
		return ""
	}
	return e.questionOf(orElse(l.exit, val(l.profile.GatewayID)), l.plan.Tunnel.PublicKey, family, l.expect.of(family))
}

func (e *Engine) questionOf(way string, key []byte, family string, want netip.Addr) string {
	if !want.IsValid() {
		return ""
	}
	h := hmac.New(sha256.New, e.hashKey)
	fmt.Fprintf(h, "address\x00%s\x00%x\x00%s\x00%s", way, key, family, want)
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// notes locks what was seen, so that the journal shows no address to anybody
// who reads it alone.
func (e *Engine) notes() cipher.AEAD { return e.sealer("addresses that were seen") }

// sealer encrypts for one purpose. Nobody can take what was sealed for another.
func (e *Engine) sealer(purpose string) cipher.AEAD {
	h := hmac.New(sha256.New, e.hashKey)
	h.Write([]byte(purpose))
	block, err := aes.NewCipher(h.Sum(nil))
	if err != nil {
		panic(err) // the key has the right length
	}
	a, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		panic(err)
	}
	return a
}

// seenWrongly is the wrong address that a question was answered with last. It
// is not valid when the last answer was right, or when there was none.
func (e *Engine) seenWrongly(q string) (a netip.Addr) {
	if q == "" || e.jn() == nil {
		return a
	}
	note, _ := e.jn().Wrong(q)
	b, err := base64.RawStdEncoding.DecodeString(note)
	if err != nil {
		return a
	}
	if b, err = e.notes().Open(nil, nil, b, []byte(q)); err == nil {
		a, _ = netip.AddrFromSlice(b)
	}
	return a
}

func (e *Engine) sawWrong(q string, a netip.Addr) {
	if e.seenWrongly(q) != a {
		// Without room on the disk it still counts, and is written with the next
		// answer.
		_ = e.jn().SetWrong(q, base64.RawStdEncoding.EncodeToString(e.notes().Seal(nil, nil, a.AsSlice(), []byte(q))))
	}
}

func (e *Engine) isWrong(q string) bool {
	if q == "" || e.jn() == nil {
		return false
	}
	_, wrong := e.jn().Wrong(q)
	return wrong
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
	return slices.ContainsFunc(l.families, func(family string) bool { return e.isWrong(e.question(l, family)) })
}

// judged turns what the service said into a status. Each family is a question of
// its own: a right IPv6 address says nothing about IPv4, and neither does it say
// anything about an IPv4 address that the exit declares and nobody has seen. That
// is the same as no answer. It says so at once, it is asked again soon, and it
// closes only the profiles that do not go on without a confirmed address.
//
// A family without a declared address does not count here. Many exits route IPv6
// into the tunnel and have none at the other end, so nobody could ever confirm
// them. The check of that family says that no answer was seen.
func (e *Engine) judged(l *link, a addresses) addresses {
	a.status, a.old = ipVerified, true
	heard := a.v4.IsValid() || a.v6.IsValid()
	wrong, silent := false, ""
	for _, family := range l.families {
		got, want := a.of(family), l.expect.of(family)
		q := e.question(l, family)
		switch {
		case !got.IsValid(): // nothing was said
			wrong = wrong || e.isWrong(q)
			if want.IsValid() {
				silent = family
			}
		case q == "":
			a.status = ipObserved
		case got == want:
			_ = e.jn().SetRight(q)
		default:
			e.sawWrong(q, got)
			wrong, a.old = true, false
		}
	}
	_ = e.jn().SaveAnswers() // what could not be written before
	switch {
	case wrong:
		a.status = ipMismatch
	case !heard:
		a.status = ipUnreachable
	case silent != "":
		a.status, a.silent = ipUnreachable, silent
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
