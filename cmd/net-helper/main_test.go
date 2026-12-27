package main

import (
	"encoding/json"
	"testing"
)

func TestNetHelperAllowlistAndRejectsArbitraryCommands(t *testing.T) {
	called := ""
	mockRun := func(stdin, name string, args ...string) (string, error) {
		called = name
		return "ok", nil
	}

	// Reject arbitrary shell action
	if _, reason, _ := dispatch(mockRun, "shell.exec", json.RawMessage(`{"stdin":"rm -rf /"}`)); reason != "PERMISSION_DENIED" {
		t.Fatalf("expected PERMISSION_DENIED, got %q", reason)
	}
	// Reject nft rule not scoped to cavevpn
	if _, reason, _ := dispatch(mockRun, "net.nftApply", json.RawMessage(`{"stdin":"flush ruleset"}`)); reason != "PROFILE_UNSUPPORTED" {
		t.Fatalf("expected rejection of non-cavevpn nft script, got %q", reason)
	}
	// Accept scoped cavevpn nftApply (calls nft --check then nft -f)
	if _, reason, mut := dispatch(mockRun, "net.nftApply", json.RawMessage(`{"stdin":"table inet cavevpn {}"}`)); reason != "" || !mut || called != "nft" {
		t.Fatalf("expected nftApply success, got reason=%q mut=%v called=%q", reason, mut, called)
	}
	// Reject invalid iface injection
	if _, reason, _ := dispatch(mockRun, "net.routeAdd", json.RawMessage(`{"iface":"wg0;id","cidr":"10.77.99.0/24"}`)); reason != "PROFILE_UNSUPPORTED" {
		t.Fatalf("expected iface injection rejected, got %q", reason)
	}
}
