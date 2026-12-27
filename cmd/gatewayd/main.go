// gatewayd is the self-hosted Linux gateway daemon (P08-02, section 3).
//   - Admin HTTP API binds EXCLUSIVELY to loopback (127.0.0.1 / ::1).
//   - Separate optional tunnel-only listener serves ONLY GET /v1/self/health.
//   - Generates a unique per-installation self-signed TLS certificate & SHA-256
//     fingerprint (never installs a root CA into any OS trust store).
package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/train-cell/cavevpn/internal/api"
	"github.com/train-cell/cavevpn/internal/changes"
	"github.com/train-cell/cavevpn/internal/enrollment"
)

func ensureLoopback(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid listen addr %q: %w", addr, err)
	}
	ip := net.ParseIP(host)
	if ip == nil && host != "localhost" {
		return fmt.Errorf("refusing non-loopback admin bind %q", addr)
	}
	if ip != nil && !ip.IsLoopback() {
		return fmt.Errorf("refusing non-loopback admin bind %q (section 3)", addr)
	}
	return nil
}

// verifyPinnedIdentity enforces E08-08: once a gateway certificate fingerprint
// or SSH host key has been pinned, any identity change MUST be rejected with a
// clear explanation, NO "proceed anyway" option, and ZERO OS trust store changes.
func verifyPinnedIdentity(pinnedFingerprint, observedFingerprint string) error {
	if pinnedFingerprint == "" {
		return fmt.Errorf("GATEWAY_IDENTITY_UNPINNED: explicit first-time fingerprint confirmation required")
	}
	if pinnedFingerprint != observedFingerprint {
		return fmt.Errorf("GATEWAY_IDENTITY_CHANGED: pinned=%s observed=%s (connection refused; no override permitted; trust store untouched)", pinnedFingerprint, observedFingerprint)
	}
	return nil
}

func ensureInstallCert(stateDir string) (string, error) {
	certPath := filepath.Join(stateDir, "gateway.crt")
	keyPath := filepath.Join(stateDir, "gateway.key")
	if b, err := os.ReadFile(certPath); err == nil {
		blk, _ := pem.Decode(b)
		if blk != nil {
			sum := sha256.Sum256(blk.Bytes)
			return "sha256:" + hex.EncodeToString(sum[:]), nil
		}
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return "", err
	}
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", err
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: "cavevpn-gateway-local"},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
		DNSNames:     []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return "", err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyBytes, _ := x509.MarshalECPrivateKey(priv)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyBytes})
	if err := os.WriteFile(certPath, certPEM, 0o644); err != nil {
		return "", err
	}
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		return "", err
	}
	sum := sha256.Sum256(der)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

func main() {
	addr := os.Getenv("CAVEVPN_GATEWAYD_ADDR")
	if addr == "" {
		addr = "127.0.0.1:7879"
	}
	if err := ensureLoopback(addr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	stateDir := os.Getenv("CAVEVPN_STATE_DIR")
	if stateDir == "" {
		stateDir = "/var/lib/cavevpn"
	}
	fp, err := ensureInstallCert(stateDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "cert init:", err)
		os.Exit(1)
	}
	hub, err := enrollment.OpenHub(filepath.Join(stateDir, "enrollments.json"), 5*time.Minute)
	if err != nil {
		fmt.Fprintln(os.Stderr, "enrollment store:", err)
		os.Exit(1)
	}
	chg := changes.NewManager(60 * time.Second)
	srv := api.New(hub, chg)

	// Optional separate tunnel-only self-health listener (E08-06)
	if selfAddr := os.Getenv("CAVEVPN_SELF_HEALTH_ADDR"); selfAddr != "" {
		go func() {
			ln, err := net.Listen("tcp", selfAddr)
			if err != nil {
				fmt.Fprintln(os.Stderr, "self-health listen:", err)
				return
			}
			fmt.Fprintln(os.Stdout, "self-health listener bound to", selfAddr)
			_ = http.Serve(ln, srv.SelfHealthHandler())
		}()
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Fprintf(os.Stdout, "gatewayd admin loopback=%s certFingerprint=%s\n", addr, fp)
	if err := http.Serve(ln, srv.Handler()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
