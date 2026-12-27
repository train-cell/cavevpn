package wgconf

import (
	"encoding/json"
	"strings"
	"testing"
)

const (
	testPriv = "yAnz5TF+lXXJte14tji3zlMNq+hd2rYUIgJBgB3fBmk="
	testPub  = "xTIBA5rboUvnH4htodjb6e697QjLERt1NAB4mZqp8Dg="
)

func TestParseValidAndPreviewExcludesPrivateKey(t *testing.T) {
	cfg := `
[Interface]
PrivateKey = ` + testPriv + `
Address = 10.77.200.2/24, fd77:200::2/64
DNS = 10.77.200.1
MTU = 1420

[Peer]
PublicKey = ` + testPub + `
Endpoint = 10.77.20.30:51820
AllowedIPs = 0.0.0.0/0, ::/0
PersistentKeepalive = 15
`
	p, err := Parse(cfg)
	if err != nil {
		t.Fatal(err)
	}
	pr := BuildPreview(p)
	if !pr.HasIPv4 || !pr.HasIPv6 || !pr.FullTunnelV4 || !pr.FullTunnelV6 || !pr.DNSConfigured {
		t.Fatalf("unexpected preview: %+v", pr)
	}
	rawJSON, _ := json.Marshal(p)
	if strings.Contains(string(rawJSON), testPriv) {
		t.Fatal("private key leaked into JSON serialization!")
	}
}

func TestE04_02RejectsExecutableHooksWithoutSideEffects(t *testing.T) {
	for _, hook := range []string{"PostUp = /bin/sh -c id", "PreUp = echo x", "PostDown = rm -rf /", "SaveConfig = true"} {
		cfg := "[Interface]\nPrivateKey = " + testPriv + "\n" + hook + "\n[Peer]\nPublicKey = " + testPub + "\nAllowedIPs = 0.0.0.0/0\n"
		if _, err := Parse(cfg); err == nil {
			t.Fatalf("expected rejection for hook %q", hook)
		}
	}
}

func TestE04_01RejectsTruncatedOversizedAndBadKeysWithoutLeakingRawText(t *testing.T) {
	if _, err := Parse(strings.Repeat("a", MaxImportBytes+10)); err == nil {
		t.Fatal("expected oversized rejection")
	}
	secretLike := "SUPERSECRET_LINE_MUST_NOT_APPEAR"
	_, err := Parse("[Interface]\nPrivateKey = " + secretLike + "\n[Peer]\nPublicKey = " + testPub + "\nAllowedIPs = 0.0.0.0/0\n")
	if err == nil {
		t.Fatal("expected bad key error")
	}
	if strings.Contains(err.Error(), secretLike) {
		t.Fatalf("raw key leaked into error message: %v", err)
	}
}
