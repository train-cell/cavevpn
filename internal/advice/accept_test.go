package advice

import (
	"strings"
	"testing"
	"unicode/utf8"
)

var (
	blocked   = Facts{Topic: State, State: "BLOCKED", Reason: "TUNNEL_LOST", Numbers: []Number{{"dnsQuestions", 1204}}}
	connected = Facts{Topic: State, State: "EXIT_ACTIVE"}
	two       = Facts{Topic: Exits, Exits: []Exit{{Rank: "MEASURED", Ms: 20, V4: true, IP: "verified"}, {Rank: "MEASURED", Ms: 45, V4: true, IP: "verified"}}}
	unknown   = Facts{Topic: Exits, Exits: []Exit{{Rank: "NOT_MEASURED", V4: true}, {Rank: "NOT_MEASURED", V4: true}}}
)

func TestAnswerThatFits(t *testing.T) {
	for name, c := range map[string]struct {
		facts        Facts
		answer, want string
	}{
		"plain":       {blocked, "STATE BLOCKED\nThe exit was lost. Your traffic waits.", "The exit was lost. Your traffic waits."},
		"denial":      {blocked, "STATE BLOCKED\nYou are not protected by the exit now.", "You are not protected by the exit now."},
		"connected":   {connected, "STATE EXIT_ACTIVE\nYour traffic is protected.", "Your traffic is protected."},
		"greek":       {blocked, "STATE BLOCKED\nΧάθηκε η έξοδος. Η κίνησή σου περιμένει.", "Χάθηκε η έξοδος. Η κίνησή σου περιμένει."},
		"markup":      {blocked, "**STATE BLOCKED**\n\n# Why\n- The <b>exit</b> was *lost*.\n1. Wait.", "Why\nThe exit was lost .\nWait."},
		"thinking":    {blocked, "<think>visit http://203.0.113.9 now</think>\nSTATE BLOCKED\nIt waits.", "It waits."},
		"invisible":   {blocked, "STATE BLOCKED\nIt\u202e wa\u200bits.\x1b\x07", "It waits."},
		"a number":    {blocked, "STATE BLOCKED\nThere were 1,204 questions over IPv4.", "There were 1,204 questions over IPv4."},
		"exits":       {two, "FASTEST 1\nExit 1 is the fastest with 20 ms, exit 2 needs 45 ms.", "Exit 1 is the fastest with 20 ms, exit 2 needs 45 ms."},
	} {
		got, ok := c.facts.Accept(c.answer)
		if !ok || strings.ReplaceAll(got, " .", ".") != strings.ReplaceAll(c.want, " .", ".") {
			t.Errorf("%s: %q, %v", name, got, ok)
		}
	}
}

func TestAnswerThatIsRefused(t *testing.T) {
	for name, c := range map[string]struct {
		facts  Facts
		answer string
	}{
		"empty":              {blocked, ""},
		"only the mark":      {blocked, "STATE BLOCKED\n\n"},
		"no mark":            {blocked, "The exit was lost."},
		"another state":      {blocked, "STATE EXIT_ACTIVE\nAll is well."},
		"claims protection":  {blocked, "STATE BLOCKED\nDo not worry about it. You are fully protected now."},
		"claims it in Greek": {blocked, "STATE BLOCKED\nΌλα καλά. Η σύνδεσή σου είναι απόλυτα ασφαλής."},
		"protection is on":   {blocked, "STATE BLOCKED\nYour protection is still active."},
		"anonymous":          {connected, "STATE EXIT_ACTIVE\nYou are anonymous."},
		"a made-up number":   {blocked, "STATE BLOCKED\nThere were 17 questions."},
		"other digits":       {blocked, "STATE BLOCKED\nThere were ١٧ questions."},
		"a link":             {blocked, "STATE BLOCKED\nOpen https://help.example to fix it."},
		"a domain":           {blocked, "STATE BLOCKED\nAsk support at vpn-help.example first."},
		"an address":         {connected, "STATE EXIT_ACTIVE\nUse 203.0.113.9 as DNS."},
		"an IPv6 address":    {connected, "STATE EXIT_ACTIVE\nUse fd00::a as DNS."},
		"a command":          {blocked, "STATE BLOCKED\nRun sudo cavevpn recover to go on."},
		"a hidden command":   {blocked, "STATE BLOCKED\nRun su\u200bdo cavevpn recover."},
		"code":               {blocked, "STATE BLOCKED\n```\nnft flush ruleset\n```"},
		"mail":               {blocked, "STATE BLOCKED\nWrite to help@office about it."},
		"not text":           {blocked, "STATE BLOCKED\n\xff\xfe"},
		"wrong exit":         {two, "FASTEST 2\nExit 2 is the fastest."},
		"wrong exit inside":  {two, "FASTEST 1\nExit 2 is the fastest."},
		"exit that is not":   {two, "FASTEST 1\nTake exit 3."},
		"safe exit":          {two, "FASTEST 1\nExit 1 is safe."},
		"guess":              {unknown, "FASTEST unknown\nExit 2 is the fastest."},
	} {
		if got, ok := c.facts.Accept(c.answer); ok || got != "" {
			t.Errorf("%s: %q is shown", name, got)
		}
	}
}

func TestLongAnswerIsCut(t *testing.T) {
	got, ok := blocked.Accept("STATE BLOCKED\n" + strings.Repeat("Η κίνηση περιμένει. ", 200))
	if n := utf8.RuneCountInString(got); !ok || n > maxText || n < maxText/2 || !strings.HasSuffix(got, "περιμένει.") {
		t.Errorf("%d characters, %v, end %q", n, ok, got[max(0, len(got)-20):])
	}
	if got, ok = blocked.Accept("STATE BLOCKED\n" + strings.Repeat("ω", 5000)); !ok || utf8.RuneCountInString(got) != maxText {
		t.Errorf("%d characters without a sentence", utf8.RuneCountInString(got))
	}
}

// The question holds codes and numbers. Whoever reads it learns no name.
func TestQuestionHoldsOnlyFacts(t *testing.T) {
	for _, f := range []Facts{blocked, two} {
		q := f.Messages("el")
		if len(q) != 2 || !strings.Contains(q[0].Content, f.mark()) || !strings.Contains(q[0].Content, "Greek") {
			t.Errorf("%v", q)
		}
	}
	if q := two.Messages("en")[1].Content; !strings.Contains(q, `"ms":20`) || !strings.Contains(q, "Exit 1") {
		t.Error(q)
	}
}
