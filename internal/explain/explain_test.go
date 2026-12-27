package explain

import (
	"errors"
	"strings"
	"testing"
)

type brokenAI struct{}

func (brokenAI) ExplainLocal(Event, string) (string, error) {
	return "", errors.New("local model missing")
}

func TestE11_06DeterministicRulesWorkWhenOptionalLocalAIMissingOrFails(t *testing.T) {
	rEl := Explain(Event{Code: "DNS_UNAVAILABLE", Missing: "DoT upstream"}, "el", false, nil)
	if rEl.Source != "deterministic-rules" || !strings.Contains(rEl.Summary, "DNS") || !strings.Contains(rEl.Summary, "DoT upstream") {
		t.Fatalf("unexpected el explain: %+v", rEl)
	}
	rEn := Explain(Event{Code: "VERIFIER_UNREACHABLE"}, "en", true, brokenAI{})
	if rEn.Source != "deterministic-rules" || !strings.Contains(rEn.Summary, "Public IP") {
		t.Fatalf("broken AI must fall back cleanly to deterministic rules: %+v", rEn)
	}
}
