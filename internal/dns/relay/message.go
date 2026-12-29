package relay

import (
	"errors"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/train-cell/cavevpn/internal/dns"
)

var errMessage = errors.New("not a usable DNS message")

const (
	typeDNAME = dnsmessage.Type(39)
	typeSVCB  = dnsmessage.Type(64)
	typeHTTPS = dnsmessage.Type(65)

	optionExtendedError = 15
	errorBlocked        = 15 // RFC 8914
	errorFiltered       = 17

	// blockedTTL is how long a program may remember that a name is blocked. It
	// is short, so an exception works a few seconds after it was made.
	blockedTTL = 10
)

// query is what the relay needs to know about a question.
type query struct {
	header   dnsmessage.Header
	question dnsmessage.Question
	edns     bool
	key      []byte
}

// readQuery accepts one ordinary question and nothing else. What the relay
// cannot read it cannot check, so it must not pass it on.
func readQuery(b, keyBuf []byte) (query, error) {
	var p dnsmessage.Parser
	var q query
	h, err := p.Start(b)
	if err != nil || h.Response || h.OpCode != 0 {
		return q, errMessage
	}
	q.header = h
	if q.question, err = p.Question(); err != nil {
		return q, errMessage
	}
	if _, err := p.Question(); err != dnsmessage.ErrSectionDone {
		return q, errMessage
	}
	if p.SkipAllAnswers() != nil || p.SkipAllAuthorities() != nil {
		return q, errMessage
	}
	for {
		r, err := p.AdditionalHeader()
		if err == dnsmessage.ErrSectionDone {
			break
		}
		if err != nil {
			return q, errMessage
		}
		q.edns = q.edns || r.Type == dnsmessage.TypeOPT
		if p.SkipAdditional() != nil {
			return q, errMessage
		}
	}
	q.key = dns.AppendKey(keyBuf[:0], q.question.Name.Data[:q.question.Name.Length])
	return q, nil
}

// redirects calls fn with the key of every name the answer leads to, until fn
// returns false.
func redirects(b, keyBuf []byte, fn func(key []byte) bool) error {
	var p dnsmessage.Parser
	h, err := p.Start(b)
	if err != nil || !h.Response || p.SkipAllQuestions() != nil {
		return errMessage
	}
	for {
		r, err := p.AnswerHeader()
		if err == dnsmessage.ErrSectionDone {
			return nil
		}
		if err != nil {
			return errMessage
		}
		var target dnsmessage.Name
		switch r.Type {
		case dnsmessage.TypeCNAME:
			c, err := p.CNAMEResource()
			if err != nil {
				return errMessage
			}
			target = c.CNAME
		case typeDNAME, typeSVCB, typeHTTPS:
			u, err := p.UnknownResource()
			if err != nil {
				return errMessage
			}
			data := u.Data
			if r.Type != typeDNAME {
				if len(data) < 3 {
					return errMessage
				}
				data = data[2:] // the priority
			}
			if target, err = plainName(data); err != nil {
				return errMessage
			}
		default:
			if p.SkipAnswer() != nil {
				return errMessage
			}
			continue
		}
		key := dns.AppendKey(keyBuf[:0], target.Data[:target.Length])
		// The root as a target means "the name itself".
		if len(key) > 0 && !fn(key) {
			return nil
		}
	}
}

// plainName reads the uncompressed name at the start of record data with the
// parser's own rules, by presenting it as a question.
func plainName(data []byte) (dnsmessage.Name, error) {
	if len(data) > 255 {
		data = data[:255]
	}
	b := make([]byte, 12, 12+255+4)
	b[5] = 1 // one question
	b = append(append(b, data...), 0, 0, 0, 0)
	var p dnsmessage.Parser
	if _, err := p.Start(b); err != nil {
		return dnsmessage.Name{}, errMessage
	}
	q, err := p.Question()
	return q.Name, err
}

// blockedAnswer says that the name does not exist and, to programs that
// understand it, that a filter is the reason.
func blockedAnswer(buf []byte, h dnsmessage.Header, q dnsmessage.Question, edns, personal bool) ([]byte, error) {
	b := dnsmessage.NewBuilder(buf[:0], dnsmessage.Header{
		ID: h.ID, Response: true, RecursionDesired: h.RecursionDesired, RecursionAvailable: true,
		CheckingDisabled: h.CheckingDisabled, RCode: dnsmessage.RCodeNameError,
	})
	b.EnableCompression()
	local := dnsmessage.MustNewName("localhost.")
	err := errors.Join(b.StartQuestions(), b.Question(q), b.StartAuthorities(),
		// Without this record programs would ask again and again.
		b.SOAResource(dnsmessage.ResourceHeader{Name: q.Name, Class: q.Class, TTL: blockedTTL},
			dnsmessage.SOAResource{NS: local, MBox: local, Serial: 1, Refresh: 3600, Retry: 900, Expire: 86400, MinTTL: blockedTTL}))
	if err != nil {
		return nil, err
	}
	if edns {
		code := byte(errorBlocked)
		if personal {
			code = errorFiltered // the person asked for it
		}
		var o dnsmessage.ResourceHeader
		if err := errors.Join(b.StartAdditionals(), o.SetEDNS0(1232, dnsmessage.RCodeNameError, false),
			b.OPTResource(o, dnsmessage.OPTResource{Options: []dnsmessage.Option{{Code: optionExtendedError, Data: []byte{0, code}}}})); err != nil {
			return nil, err
		}
	}
	return b.Finish()
}
