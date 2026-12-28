package exitrole

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestExitRolePlanPreservesSSHBlocksWANDNSAndExcludesPrivateKey(t *testing.T) {
	p, err := BuildPlan(Spec{
		WANIface:   "eth0",
		WGPort:     51820,
		SSHPort:    22,
		PublicIPv4: "198.51.100.30",
		PublicIPv6: "2001:db8::30",
		ExitPubKey: "xTIBA5rboUvnH4htodjb6e697QjLERt1NAB4mZqp8Dg=",
		DryRun:     true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.NftablesScript, "tcp dport 22 accept") {
		t.Fatal("E08-07: SSH must be preserved in exit nftables")
	}
	if !strings.Contains(p.NftablesScript, `iifname "wg0" udp dport 53 accept`) {
		t.Fatal("DNS must be accepted ONLY on wg0")
	}
	if !strings.Contains(p.UnboundConfig, "access-control: 0.0.0.0/0 refuse") {
		t.Fatal("Unbound must refuse WAN queries")
	}
	if p.DesktopImport.ContainsPrivKey {
		t.Fatal("desktop import must NEVER contain a private key")
	}
	raw, _ := json.Marshal(p.DesktopImport)
	if strings.Contains(string(raw), `"privateKey"`) {
		t.Fatalf("privateKey field leaked: %s", raw)
	}
}
