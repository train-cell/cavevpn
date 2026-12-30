package netstate

import (
	"encoding/base64"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"testing"
	"time"
)

func testKey(n byte) string {
	raw := make([]byte, 32)
	raw[0], raw[31] = n, 7
	return base64.StdEncoding.EncodeToString(raw)
}

func testHost() Host {
	return Host{
		SchemaVersion: 1, Role: RoleGateway, Name: "home", WANIface: "wan0", LANIface: "lan0", ListenPort: 51820,
		Tunnel4: netip.MustParsePrefix("10.83.100.0/24"), Tunnel6: netip.MustParsePrefix("fd83:100::/64"),
		Endpoints: []netip.Addr{netip.MustParseAddr("10.83.10.2")}, Dedicated: true, Management: []Port{{"tcp", 22}},
		Upstream: Upstream{ProviderID: "quad9", Servers: []netip.AddrPort{netip.MustParseAddrPort("9.9.9.9:853"), netip.MustParseAddrPort("[2620:fe::fe]:853")}, TLSName: "dns.quad9.net"},
	}
}

func testExit() Exit {
	return Exit{ID: "ex-1", Slot: 4, Label: "Server", PublicKey: testKey(1), OwnKey: testKey(2),
		Endpoint: netip.MustParseAddrPort("203.0.113.9:51820"), Address4: netip.MustParseAddr("10.84.0.40")}
}

func testView() View {
	h := testHost()
	a, _, _ := h.Device(0)
	_, a6, _ := h.Device(0)
	b, b6, _ := h.Device(1)
	c, c6, _ := h.Device(2)
	soon := time.Now().Add(time.Minute)
	return View{
		Host: h, Exits: map[string]Exit{"ex-1": testExit()}, DaemonUID: 901, ResolverUID: 902,
		Policy: Policy{SchemaVersion: 1, Revision: 3,
			Profiles: []Profile{{ID: "home", Slot: 1, Mode: ModeHome, Filters: []string{"ads"}}, {ID: "away", Slot: 2, Mode: ModeExit, ExitID: "ex-1", Filters: []string{"ads", "malware"}}, {ID: "unused", Slot: 3, Mode: ModeHome}},
			Groups:   []Group{{"family", "home"}, {"private", "away"}},
			Rules:    []Rule{{ID: "r1", GroupID: "family", Destination: netip.MustParseAddr("192.168.1.40"), Service: Port{"tcp", 8009}, Reason: "tv"}},
		},
		Peers: []Peer{
			{ID: "d1", PublicKey: testKey(11), Address4: a.Addr(), Address6: a6.Addr(), GroupID: "family", State: PeerActive},
			{ID: "d2", PublicKey: testKey(12), Address4: b.Addr(), Address6: b6.Addr(), GroupID: "private", State: PeerActive},
			{ID: "d3", PublicKey: testKey(13), Address4: c.Addr(), Address6: c6.Addr(), GroupID: "family", State: PeerPending, ExpiresAt: &soon},
		},
	}
}

func chain(t *testing.T, rules, name string) string {
	t.Helper()
	m := regexp.MustCompile(`(?s)\n  chain ` + name + ` \{\n(.*?)\n  \}\n`).FindStringSubmatch(rules)
	if m == nil {
		t.Fatalf("no chain %s in\n%s", name, rules)
	}
	return m[1]
}

func TestHostValidation(t *testing.T) {
	if err := testHost().Validate(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Host){
		"interface with a command": func(h *Host) { h.WANIface = `eth0"; drop` },
		"plain name lookups":       func(h *Host) { h.Upstream.Servers[0] = netip.MustParseAddrPort("9.9.9.9:53") },
		"public tunnel range":      func(h *Host) { h.Tunnel4 = netip.MustParsePrefix("203.0.113.0/24") },
		"range too small":          func(h *Host) { h.Tunnel4 = netip.MustParsePrefix("10.83.100.0/28") },
		"no endpoint":              func(h *Host) { h.Endpoints = nil },
		"unknown role":             func(h *Host) { h.Role = "router" },
		"certificate name":         func(h *Host) { h.Upstream.TLSName = "a b" },
		"port protocol":            func(h *Host) { h.KeepOpen = []Port{{"icmp", 1}} },
	} {
		h := testHost()
		change(&h)
		if h.Validate() == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestDeviceAddressesNeverCollideWithServices(t *testing.T) {
	h := testHost()
	seen := map[netip.Addr]bool{h.Gateway4(): true}
	for s := 1; s <= MaxSlots; s++ {
		seen[h.Resolver4(s)] = true
	}
	for i := range h.DeviceSlots() {
		v4, v6, ok := h.Device(i)
		if !ok || seen[v4.Addr()] || !h.Tunnel4.Contains(v4.Addr()) || !h.Tunnel6.Contains(v6.Addr()) {
			t.Fatalf("device %d: %v %v", i, v4, v6)
		}
		seen[v4.Addr()] = true
		if !h.deviceAddress(v4.Addr(), v6.Addr()) {
			t.Fatalf("own address %v refused", v4)
		}
	}
	if _, _, ok := h.Device(h.DeviceSlots()); ok {
		t.Fatal("address past the end")
	}
	if h.deviceAddress(h.Gateway4(), h.Gateway6()) || h.deviceAddress(h.Resolver4(1), h.Resolver6(1)) {
		t.Fatal("a device may take a service address")
	}
	a, _, _ := h.Device(0)
	_, other, _ := h.Device(1)
	if h.deviceAddress(a.Addr(), other.Addr()) {
		t.Fatal("mixed address pair accepted")
	}
}

func TestPolicyValidation(t *testing.T) {
	v := testView()
	if err := v.Policy.Validate(v.Host, v.Exits); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Policy){
		"exit that does not exist":     func(p *Policy) { p.Profiles[1].ExitID = "ex-9" },
		"rule to a public address":     func(p *Policy) { p.Rules[0].Destination = netip.MustParseAddr("8.8.8.8") },
		"rule into the tunnel":         func(p *Policy) { p.Rules[0].Destination = netip.MustParseAddr("10.83.100.40") },
		"rule for an external profile": func(p *Policy) { p.Rules[0].GroupID = "private" },
		"malware exception": func(p *Policy) {
			p.Exceptions = []Exception{{ID: "e1", Domain: "a.org", Category: "malware", ExpiresAt: time.Now()}}
		},
		"exception without end": func(p *Policy) { p.Exceptions = []Exception{{ID: "e1", Domain: "a.org", Category: "ads"}} },
		"exception with a line break": func(p *Policy) {
			p.Exceptions = []Exception{{ID: "e1", Domain: "a.org\n*", Category: "ads", ExpiresAt: time.Now()}}
		},
		"same slot twice":            func(p *Policy) { p.Profiles[0].Slot = 2 },
		"group without a profile":    func(p *Policy) { p.Groups[0].ProfileID = "none" },
		"combined with a filter off": func(p *Policy) { p.Profiles[1].Combined = true },
		"file path from the daemon":  func(p *Policy) { u := v.Host.Upstream; u.CAFile = "/etc/shadow"; p.Upstream = &u },
		"exit role profile":          func(p *Policy) { p.Profiles[0].Mode = ModeServer },
	} {
		p := v.Policy.Clone()
		change(&p)
		if p.Validate(v.Host, v.Exits) == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestMainRulesSeparateProfiles(t *testing.T) {
	v := testView()
	r := v.Main()
	if strings.Contains(r, "unused") || strings.Contains(r, "leave_3") {
		t.Error("a profile nobody follows has rules")
	}
	peers := regexp.MustCompile(`(?s)map peer4 \{.*?\n  \}`).FindString(r)
	if !strings.Contains(peers, v.Peers[0].Address4.String()+" : 0xca7e0001") || !strings.Contains(peers, v.Peers[1].Address4.String()+" : 0xca7e0002") {
		t.Errorf("devices do not map to their profile:\n%s", peers)
	}
	if strings.Contains(peers, v.Peers[2].Address4.String()) {
		t.Error("a waiting device has a profile")
	}
	away := chain(t, r, "leave_2")
	if strings.Contains(away, "wan0") || strings.Contains(away, "lan0") {
		t.Errorf("an external profile mentions the home connection:\n%s", away)
	}
	if !strings.Contains(away, "meta nfproto ipv6") {
		t.Error("an exit without IPv6 does not refuse IPv6")
	}
	nat := chain(t, r, "share_address")
	if strings.Contains(nat, "0xca7e0002") {
		t.Error("an external profile would share the home address")
	}
	if back := chain(t, r, "return_2"); !strings.Contains(back, `"cavevpnr4"`) || strings.Contains(back, "wan0") {
		t.Errorf("answers for an external profile may come from elsewhere:\n%s", back)
	}
	home := chain(t, r, "leave_1")
	allow, refuse := strings.Index(home, "192.168.1.40"), strings.Index(home, "@private4")
	if allow < 0 || refuse < 0 || allow > refuse {
		t.Errorf("rule order:\n%s", home)
	}
}

// Only a device hears that its path is closed. What still comes for it from
// outside gets no answer, because an answer to a website leaves through the house.
func TestAClosedPathAnswersNobodyOutside(t *testing.T) {
	v := testView()
	v.Closed = []int{2}
	text := v.Main()
	if out := chain(t, text, "device_out"); !strings.Contains(out, "jump gate\n") {
		t.Errorf("a device is not told:\n%s", out)
	}
	in := chain(t, text, "device_in")
	for _, bad := range []string{"gate", "refuse", "reject"} {
		if strings.Contains(in, bad) {
			t.Errorf("%q answers a website:\n%s", bad, in)
		}
	}
	closed, open := strings.Index(in, "meta mark @closed counter name drop_closed drop comment "), strings.Index(in, "vmap")
	if closed < 0 || open < closed {
		t.Errorf("a closed path lets answers in:\n%s", in)
	}
}

// Building the machine takes a moment. A reset would end every connection that
// is open, so a pause drops without a word, and only a closed path answers.
func TestAPauseIsSilent(t *testing.T) {
	v := testView()
	v.Closed = []int{1}
	text := v.Pause().Main()
	i := strings.Index(text, "meta mark @paused counter name drop_closed drop comment ")
	j := strings.Index(text, "meta mark @closed counter name drop_closed goto refuse comment ")
	if i < 0 || j < i {
		t.Fatalf("the pause has to come first: %d, %d", i, j)
	}
	set := func(name string) string {
		return regexp.MustCompile(`(?s)set ` + name + ` \{.*?\n  \}`).FindString(text)
	}
	for _, p := range v.Policy.InUse() {
		if !strings.Contains(set("paused"), fmt.Sprintf("0x%08x", Mark(p.Slot))) {
			t.Errorf("slot %d goes on", p.Slot)
		}
	}
	if c := set("closed"); c == "" || strings.Contains(c, "0x") {
		t.Errorf("somebody is told: %q", c)
	}
	if len(v.Closed) != 1 || len(v.Paused) != 0 {
		t.Error("the view it came from has changed")
	}
}

func TestWireGuardPortFacesTheRightWay(t *testing.T) {
	v := testView()
	if wg := chain(t, v.Main(), "wireguard"); !strings.Contains(wg, `iifname "lan0"`) || strings.Contains(wg, `"wan0"`) {
		t.Errorf("gateway:\n%s", wg)
	}
	v.Host.Role, v.Host.LANIface = RoleExit, ""
	v.Policy = Policy{SchemaVersion: 1, Profiles: []Profile{{ID: "server", Slot: 1, Mode: ModeServer}}, Groups: []Group{{"devices", "server"}}}
	in := chain(t, v.Main(), "reach_machine")
	if !strings.Contains(in, "tcp dport 22 accept") || !strings.Contains(in, "policy drop") || strings.Contains(in, "dport 53 accept") {
		t.Errorf("exit:\n%s", in)
	}
}

// Most machines at home have one cable. The house and the Internet arrive on the
// same card then, and only the address says who is asking.
func TestOneCardIsTheHouseAndTheInternet(t *testing.T) {
	two, one := testView(), testView()
	one.Host.LANIface = one.Host.WANIface
	two.OnLink = prefixes("198.51.100.0/24", "2001:db8:5::/64")
	one.OnLink = two.OnLink
	if err := one.Host.Validate(); err != nil {
		t.Fatal(err)
	}
	r := one.Main()
	// The rules are the ones of two cards with one name instead of two. What is
	// true there is true here, unless a rule leaned on the name of the card.
	if want := strings.NewReplacer(`{ "wan0", "lan0" }`, `{ "wan0" }`, `"lan0"`, `"wan0"`).Replace(two.Main()); r != want {
		t.Errorf("one card has rules of its own:\n%s\nwanted\n%s", r, want)
	}
	local := regexp.MustCompile(`^\s*iifname "wan0" ip6? saddr \{ (10\.0\.0\.0/8|fc00::/7), `)
	for _, name := range []string{"wireguard", "reach_machine"} {
		for _, l := range strings.Split(chain(t, r, name), "\n") {
			if strings.Contains(l, "wan0") && !local.MatchString(l) {
				t.Errorf("%s lets the Internet in: %s", name, l)
			}
		}
	}
	// The way out is the card on which the neighbours are, so they have to be
	// refused before anything may leave.
	leave := chain(t, r, "leave_1")
	out := strings.Index(leave, `oifname "wan0" accept`)
	for _, set := range []string{"@private4", "@private6", "@onlink4", "@onlink6"} {
		if i := strings.Index(leave, "daddr "+set+" counter name drop_private goto refuse"); i < 0 || i > out {
			t.Errorf("a device reaches %s:\n%s", set, leave)
		}
	}
	// What the owner opened still answers, so its packets need the address of the machine.
	if nat := chain(t, r, "share_address"); strings.Count(nat, `oifname { "wan0" } meta mark { 0xca7e0001 }`) != 2 {
		t.Errorf("a machine at home would answer an address that it does not know:\n%s", nat)
	}
	// The machine is no router for the house: nothing goes in and out of the same card.
	through := chain(t, r, "pass_through")
	if !strings.Contains(through, "policy drop") || strings.Contains(through, "accept") || strings.Contains(through, "wan0") {
		t.Errorf("neighbours pass through:\n%s", through)
	}
}

// After encryption a packet still belongs to the program that wrote the inner
// one. An answer of the daemon or a resolver leaves as such a packet, so the
// limits on those programs must not see it.
func TestEncryptedAnswersMayLeave(t *testing.T) {
	v := testView()
	out := chain(t, v.Main(), "own_programs")
	pass, limit := strings.Index(out, fmt.Sprintf("udp sport %d accept", v.Host.ListenPort)), strings.Index(out, "skuid")
	if pass < 0 || limit < 0 || pass > limit {
		t.Errorf("order of the output rules:\n%s", out)
	}
}

// Many systems check the way back of every packet. An answer has to carry the
// profile of its device before that check, or the kernel drops it.
func TestAnswersCarryTheirProfileBeforeRouting(t *testing.T) {
	in := chain(t, testView().Main(), "mark_in")
	if !strings.Contains(in, "hook prerouting") || strings.Count(in, "ct direction reply meta mark set ct original") != 2 {
		t.Errorf("marking of answers:\n%s", in)
	}
	for line := range strings.Lines(in) {
		if strings.Contains(line, "ct direction reply") && strings.Contains(line, "cavevpnr") {
			t.Errorf("answers from an exit are left out: %s", line)
		}
	}
}

// Behind an exit server stand the owner's own resolvers. They send encrypted
// lookups through it, and only readable ones have to stop there.
func TestExitServerPassesEncryptedNamesOnly(t *testing.T) {
	v := testView()
	if home := chain(t, v.Main(), "leave_1"); !strings.Contains(home, "th dport { 53, 853 } counter name drop_dns") {
		t.Errorf("home:\n%s", home)
	}
	v.Host.Role, v.Host.LANIface = RoleExit, ""
	v.Policy = Policy{SchemaVersion: 1, Profiles: []Profile{{ID: "server", Slot: 1, Mode: ModeServer}}, Groups: []Group{{"devices", "server"}}}
	if out := chain(t, v.Main(), "leave_1"); !strings.Contains(out, "th dport 53 counter name drop_dns") || strings.Contains(out, "853") {
		t.Errorf("exit:\n%s", out)
	}
}

func TestSharedMachineKeepsItsOwnTraffic(t *testing.T) {
	v := testView()
	v.Host.Dedicated = false
	r := v.Main()
	if strings.Contains(r, "policy drop") {
		t.Error("a shared machine must not refuse unrelated traffic")
	}
	if strings.Contains(chain(t, r, "reach_machine"), "dport 22") {
		t.Error("a shared machine has rules about somebody else's service")
	}
}

func TestNamespaceHasOneWayOut(t *testing.T) {
	v := testView()
	r := v.Namespace(v.Exits["ex-1"])
	if strings.Contains(r, "wan0") || strings.Contains(r, "lan0") {
		t.Fatal("the namespace knows the home connection")
	}
	for _, name := range []string{"pass_through", "leave_namespace", "reach_namespace"} {
		if !strings.Contains(chain(t, r, name), "policy drop") {
			t.Errorf("%s is open by default", name)
		}
	}
	if strings.Contains(chain(t, r, "pass_through"), "ip6 saddr") {
		t.Error("IPv6 passes to an exit without IPv6")
	}
}

func TestResolverSettings(t *testing.T) {
	v := testView()
	f := ResolverFiles{StateDir: "/s", FilterDir: "/f", Control: "/c", CABundle: "/ca", RootAnchor: "/r"}
	conf, err := v.Resolver(v.Policy.Profiles[1], f)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"forward-first: no", "forward-tls-upstream: yes", "9.9.9.9@853#dns.quad9.net", "log-queries: no", "0.0.0.0/0 refuse"} {
		if !strings.Contains(conf, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(conf, "2620:fe") {
		t.Error("an exit without IPv6 uses an IPv6 resolver")
	}
	bad, ads := strings.Index(conf, `"malware.rpz.cavevpn"`), strings.Index(conf, `"allow-ads.rpz.cavevpn"`)
	if bad < 0 || ads < 0 || bad > ads {
		t.Error("an exception could come before the malware filter")
	}
	if strings.Contains(conf, "allow-malware") {
		t.Error("malware has an exception list")
	}
	e := v.Exits["ex-1"]
	e.Address4, e.Address6 = netip.Addr{}, netip.MustParseAddr("fd84::40")
	v.Exits["ex-1"] = e
	v.Host.Upstream.Servers = v.Host.Upstream.Servers[:1]
	if _, err := v.Resolver(v.Policy.Profiles[1], f); err == nil {
		t.Error("a resolver nobody can reach was accepted")
	}
}

func TestExpiryIsFinal(t *testing.T) {
	now := time.Now()
	end := now.Add(time.Minute)
	p := testView().Policy
	p.Rules[0].ExpiresAt = &end
	p.Exceptions = []Exception{{ID: "e", Domain: "a.org", Category: "ads", ExpiresAt: end.Add(time.Hour)}}
	if at, ok := p.NextExpiry(); !ok || !at.Equal(end) {
		t.Fatalf("next expiry %v", at)
	}
	if got := p.WithoutExpired(end); len(got.Rules) != 0 || len(got.Exceptions) != 1 {
		t.Fatalf("%d rules, %d exceptions", len(got.Rules), len(got.Exceptions))
	}
	if len(p.Rules) != 1 {
		t.Fatal("the original changed")
	}
}

func TestKeysHaveOneSpelling(t *testing.T) {
	good := testKey(9)
	if _, err := ParseKey(good); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{good + "\n", " " + good, good[:43], strings.Repeat("A", 43) + "="} {
		if _, err := ParseKey(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if !SameCode(KeyCode(good), strings.ToLower(strings.ReplaceAll(KeyCode(good), "-", " "))) || SameCode("", "") {
		t.Fatal("code comparison")
	}
}
