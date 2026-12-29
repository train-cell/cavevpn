package advice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ValidURL accepts only a program on this computer: http, the number of a
// loopback address, and a port. A name is refused, also localhost, because
// whoever answers for names could send the question elsewhere.
func ValidURL(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		return false
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.ParseUint(p, 10, 16); err != nil || n == 0 {
			return false
		}
	}
	a, err := netip.ParseAddr(u.Hostname())
	return err == nil && a.IsLoopback() && !a.Is4In6() && a.Zone() == ""
}

var name = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@-]{0,99}$`)

// host is what follows the sign of a mail address.
var host = regexp.MustCompile(`@.*\.`)

// ValidName accepts the names that programs give to their models. The name is
// shown next to a text, so it must not look like a link or a person.
func ValidName(s string) bool {
	return name.MatchString(s) && !strings.Contains(s, "://") && !host.MatchString(s)
}

// ErrUnreachable means that no program gave an answer in the form it should
// have.
var ErrUnreachable = errors.New("the local model did not answer")

const (
	maxAnswer = 64 << 10
	maxTokens = 800
)

// Message is one part of a question.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Complete asks a program on this computer once, in the form that most of them
// understand. The text it returns is not checked: Accept does that.
func Complete(ctx context.Context, address, model string, question []Message) (string, error) {
	if !ValidURL(address) || !ValidName(model) {
		return "", ErrUnreachable
	}
	b, err := json.Marshal(map[string]any{"model": model, "messages": question, "stream": false, "temperature": 0, "max_tokens": maxTokens})
	if err != nil {
		return "", ErrUnreachable
	}
	// Proxy is empty: also a proxy that the system sets must not see this.
	t := &http.Transport{DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 16 << 10, TLSHandshakeTimeout: time.Second}
	defer t.CloseIdleConnections()
	h := http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return ErrUnreachable }}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(address, "/")+"/v1/chat/completions", bytes.NewReader(b))
	if err != nil {
		return "", ErrUnreachable
	}
	r.Header.Set("User-Agent", "advice")
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json")
	fail := func() (string, error) {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", ErrUnreachable
	}
	resp, err := h.Do(r)
	if err != nil {
		return fail()
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	if err != nil || resp.StatusCode != http.StatusOK || len(body) > maxAnswer {
		return fail()
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(body, &out) != nil || len(out.Choices) == 0 {
		return "", ErrUnreachable
	}
	return out.Choices[0].Message.Content, nil
}
