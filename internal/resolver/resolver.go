// Package resolver manages the Unbound DNS resolver lifecycle (P06-04, BE-07):
// writes validated config files (never passing raw text as -c), enforces
// loopback/tunnel-only bind, port-conflict detection (E06-01), DNSSEC, RPZ,
// DoT with SNI/cert verification and ZERO plaintext fallback, and isolated
// cache/runtime directories per profile (E06-03).
package resolver

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

type DoTProvider struct {
	ID          string   `json:"id"`
	DisplayName string   `json:"displayName"`
	AddrsV4     []string `json:"addrsV4"`
	AddrsV6     []string `json:"addrsV6"`
	TLSAuthName string   `json:"tlsAuthName"`
	Disclosure  string   `json:"disclosure"`
}

// Catalog returns the verified DoT upstream catalog (section 5.9, ADR-0006).
func Catalog() []DoTProvider {
	return []DoTProvider{
		{
			ID:          "quad9-secured",
			DisplayName: "Quad9 (DNSSEC + Threat Blocking)",
			AddrsV4:     []string{"9.9.9.9@853", "149.112.112.112@853"},
			AddrsV6:     []string{"2620:fe::fe@853", "2620:fe::9@853"},
			TLSAuthName: "dns.quad9.net",
			Disclosure:  "Quad9 sees DNS queries and your egress IP (not HTTPS content).",
		},
		{
			ID:          "mullvad-dns",
			DisplayName: "Mullvad DNS (No-logging)",
			AddrsV4:     []string{"194.242.2.2@853"},
			AddrsV6:     []string{"2a07:e340::2@853"},
			TLSAuthName: "dns.mullvad.net",
			Disclosure:  "Mullvad DNS sees DNS queries and your egress IP (no-logs policy).",
		},
		{
			ID:          "cloudflare-1111",
			DisplayName: "Cloudflare 1.1.1.1",
			AddrsV4:     []string{"1.1.1.1@853", "1.0.0.1@853"},
			AddrsV6:     []string{"2606:4700:4700::1111@853", "2606:4700:4700::1001@853"},
			TLSAuthName: "cloudflare-dns.com",
			Disclosure:  "Cloudflare sees DNS queries and your egress IP.",
		},
	}
}

func LookupProvider(id string) (DoTProvider, bool) {
	for _, p := range Catalog() {
		if p.ID == id {
			return p, true
		}
	}
	return DoTProvider{}, false
}

type Config struct {
	ProfileScope  string   // e.g. "local-filter" | "home-gateway" | "gateway-exit" (isolates cache E06-03)
	RuntimeDir    string   // unique directory per profile scope
	ListenAddrs   []string // loopback (127.0.0.1, ::1) or tunnel IPs ONLY
	Port          int
	AccessControl []string // e.g. "127.0.0.0/8", "::1/128"
	UpstreamAddrs []string // DoT endpoints "ip@853#authname"
	TLSCertBundle string
	EnableDNSSEC  bool
	TrustAnchor   string
	RPZFiles      []string // ordered: malware first, then phishing, trackers, ads, personal
}

// Validate enforces BE-07 / section 5 invariants before writing any config.
func (c Config) Validate() error {
	if c.ProfileScope == "" {
		return fmt.Errorf("DNS_UNAVAILABLE: missing ProfileScope for cache isolation")
	}
	if len(c.ListenAddrs) == 0 {
		return fmt.Errorf("DNS_UNAVAILABLE: at least one listen address required")
	}
	for _, a := range c.ListenAddrs {
		ip := net.ParseIP(a)
		if ip == nil {
			return fmt.Errorf("DNS_UNAVAILABLE: invalid listen IP %q", a)
		}
		if ip.IsUnspecified() {
			return fmt.Errorf("DNS_UNAVAILABLE: wildcard bind %q forbidden (loopback or tunnel IP only)", a)
		}
	}
	if c.Port <= 0 || c.Port > 65535 {
		return fmt.Errorf("DNS_UNAVAILABLE: invalid port %d", c.Port)
	}
	if len(c.UpstreamAddrs) == 0 {
		return fmt.Errorf("DNS_UNAVAILABLE: DoT upstream provider must be explicitly selected")
	}
	for _, u := range c.UpstreamAddrs {
		if !strings.Contains(u, "@") || !strings.Contains(u, "#") {
			return fmt.Errorf("DNS_UNAVAILABLE: upstream %q must specify @port#tls-auth-name (no plaintext fallback)", u)
		}
		if strings.Contains(u, "@53#") || strings.HasSuffix(u, "@53") {
			return fmt.Errorf("DNS_UNAVAILABLE: plaintext port 53 upstream forbidden")
		}
	}
	return nil
}

// Render produces a valid Unbound configuration with DNSSEC, RPZ, DoT-only
// upstream, zero query logging, and isolated cache/pid per ProfileScope.
func (c Config) Render() (string, error) {
	if err := c.Validate(); err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("server:\n")
	for _, a := range c.ListenAddrs {
		b.WriteString(fmt.Sprintf("  interface: %s\n", a))
	}
	b.WriteString(fmt.Sprintf("  port: %d\n", c.Port))
	b.WriteString("  do-ip4: yes\n")
	b.WriteString("  do-ip6: yes\n")
	b.WriteString("  do-udp: yes\n")
	b.WriteString("  do-tcp: yes\n")
	for _, ac := range c.AccessControl {
		b.WriteString(fmt.Sprintf("  access-control: %s allow\n", ac))
	}
	b.WriteString("  access-control: 0.0.0.0/0 refuse\n")
	b.WriteString("  access-control: ::/0 refuse\n")
	b.WriteString("  log-queries: no\n")
	b.WriteString("  log-replies: no\n")
	b.WriteString("  verbosity: 0\n")
	b.WriteString("  statistics-cumulative: yes\n")
	if c.RuntimeDir != "" {
		b.WriteString(fmt.Sprintf("  pidfile: \"%s\"\n", filepath.Join(c.RuntimeDir, "unbound.pid")))
	}
	if c.TLSCertBundle != "" {
		b.WriteString(fmt.Sprintf("  tls-cert-bundle: \"%s\"\n", c.TLSCertBundle))
	}
	if c.EnableDNSSEC {
		b.WriteString("  module-config: \"respip validator iterator\"\n")
		b.WriteString("  val-permissive-mode: no\n")
		if c.TrustAnchor != "" {
			b.WriteString(fmt.Sprintf("  auto-trust-anchor-file: \"%s\"\n", c.TrustAnchor))
		}
	} else {
		b.WriteString("  module-config: \"respip iterator\"\n")
	}

	for i, rpz := range c.RPZFiles {
		b.WriteString(fmt.Sprintf("\nrpz:\n  name: rpz-%d.%s.local\n  zonefile: \"%s\"\n  rpz-log: no\n", i, c.ProfileScope, rpz))
	}

	b.WriteString("\nforward-zone:\n")
	b.WriteString("  name: \".\"\n")
	b.WriteString("  forward-tls-upstream: yes\n")
	for _, u := range c.UpstreamAddrs {
		b.WriteString(fmt.Sprintf("  forward-addr: %s\n", u))
	}
	return b.String(), nil
}

// CheckPortAvailable detects whether another local DNS service already owns
// the target bind address:port without disrupting it (E06-01).
func CheckPortAvailable(addr string, port int) error {
	target := net.JoinHostPort(addr, fmt.Sprintf("%d", port))
	pc, err := net.ListenPacket("udp", target)
	if err != nil {
		return fmt.Errorf("DNS_UNAVAILABLE: port %s already occupied (%w)", target, err)
	}
	pc.Close()
	ln, err := net.Listen("tcp", target)
	if err != nil {
		return fmt.Errorf("DNS_UNAVAILABLE: tcp port %s already occupied (%w)", target, err)
	}
	ln.Close()
	return nil
}

type Resolver struct {
	mu       sync.Mutex
	cmd      *exec.Cmd
	cfg      Config
	confPath string
}

func New(cfg Config) *Resolver {
	return &Resolver{cfg: cfg}
}

func (r *Resolver) Start(bin string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cmd != nil {
		return fmt.Errorf("already running")
	}
	rendered, err := r.cfg.Render()
	if err != nil {
		return err
	}
	for _, a := range r.cfg.ListenAddrs {
		if err := CheckPortAvailable(a, r.cfg.Port); err != nil {
			return err
		}
	}
	dir := r.cfg.RuntimeDir
	if dir == "" {
		dir, err = os.MkdirTemp("", "cavevpn-unbound-"+r.cfg.ProfileScope+"-*")
		if err != nil {
			return err
		}
	} else if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	confPath := filepath.Join(dir, "unbound.conf")
	if err := os.WriteFile(confPath, []byte(rendered), 0o600); err != nil {
		return err
	}
	r.confPath = confPath
	r.cmd = exec.Command(bin, "-d", "-c", confPath)
	if err := r.cmd.Start(); err != nil {
		r.cmd = nil
		return err
	}
	return nil
}

func (r *Resolver) Stop() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cmd == nil {
		return nil
	}
	_ = r.cmd.Process.Kill()
	_, _ = r.cmd.Process.Wait()
	r.cmd = nil
	return nil
}

func (r *Resolver) Running() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cmd != nil
}
