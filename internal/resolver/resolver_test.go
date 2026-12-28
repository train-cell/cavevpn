package resolver

import (
	"net"
	"strings"
	"testing"
)

func TestCatalogAndRenderEnforcesDoTDNSSECRPZ(t *testing.T) {
	cat := Catalog()
	if len(cat) < 2 {
		t.Fatalf("expected >= 2 DoT providers, got %d", len(cat))
	}
	q9, ok := LookupProvider("quad9-secured")
	if !ok || q9.TLSAuthName != "dns.quad9.net" {
		t.Fatalf("unexpected quad9 provider: %+v", q9)
	}

	cfg := Config{
		ProfileScope:  "local-filter",
		RuntimeDir:    t.TempDir(),
		ListenAddrs:   []string{"127.0.0.1", "::1"},
		Port:          5353,
		AccessControl: []string{"127.0.0.0/8", "::1/128"},
		UpstreamAddrs: []string{"9.9.9.9@853#dns.quad9.net", "2620:fe::fe@853#dns.quad9.net"},
		EnableDNSSEC:  true,
		RPZFiles:      []string{"/tmp/malware.rpz", "/tmp/ads.rpz"},
	}
	out, err := cfg.Render()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"do-ip4: yes",
		"do-ip6: yes",
		"log-queries: no",
		"forward-tls-upstream: yes",
		"val-permissive-mode: no",
		"respip validator iterator",
		"9.9.9.9@853#dns.quad9.net",
		"rpz-0.local-filter.local",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("rendered unbound.conf missing %q:\n%s", want, out)
		}
	}
}

func TestRejectsWildcardAndPlaintextUpstream(t *testing.T) {
	badWildcard := Config{
		ProfileScope:  "local",
		ListenAddrs:   []string{"0.0.0.0"},
		Port:          5353,
		UpstreamAddrs: []string{"9.9.9.9@853#dns.quad9.net"},
	}
	if _, err := badWildcard.Render(); err == nil {
		t.Fatal("expected wildcard bind rejection")
	}

	badPlaintext := Config{
		ProfileScope:  "local",
		ListenAddrs:   []string{"127.0.0.1"},
		Port:          5353,
		UpstreamAddrs: []string{"9.9.9.9@53#dns.quad9.net"},
	}
	if _, err := badPlaintext.Render(); err == nil {
		t.Fatal("expected plaintext port 53 rejection")
	}

	noChoice := Config{
		ProfileScope: "local",
		ListenAddrs:  []string{"127.0.0.1"},
		Port:         5353,
	}
	if _, err := noChoice.Render(); err == nil {
		t.Fatal("expected error when no DoT provider chosen (section 5.9)")
	}
}

func TestE06_01OccupiedPortDetectedWithoutDisruptingExisting(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	port := pc.LocalAddr().(*net.UDPAddr).Port

	if err := CheckPortAvailable("127.0.0.1", port); err == nil {
		t.Fatalf("expected port conflict on 127.0.0.1:%d", port)
	}
}
