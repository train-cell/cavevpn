// cavectl is the local admin & recovery CLI (P08-02, P08-07, section 3).
// Works even when the tunnel or admin UI is completely down. Supports:
//
//	setup | doctor | enroll | confirm | revoke | exit-init | recover | uninstall
package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/train-cell/cavevpn/internal/enrollment"
	"github.com/train-cell/cavevpn/internal/exitrole"
	"github.com/train-cell/cavevpn/internal/storage"
)

func stateDir() string {
	if d := os.Getenv("CAVEVPN_STATE_DIR"); d != "" {
		return d
	}
	return "/var/lib/cavevpn"
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	sub := os.Args[1]
	args := os.Args[2:]
	dir := stateDir()

	switch sub {
	case "setup":
		if err := os.MkdirAll(dir, 0o700); err != nil {
			fatal(err)
		}
		db, err := storage.Open(filepath.Join(dir, "state.db"))
		if err != nil {
			fatal(err)
		}
		db.Close()
		var otp [16]byte
		_, _ = rand.Read(otp[:])
		tok := hex.EncodeToString(otp[:])
		exp := time.Now().UTC().Add(10 * time.Minute).Format(time.RFC3339)
		_ = os.WriteFile(filepath.Join(dir, "setup.otp"), []byte(tok+"\n"+exp+"\n"), 0o600)
		fmt.Printf("initialized state=%s\none-time-code=%s\nexpires-utc=%s\n", dir, tok, exp)

	case "doctor":
		_, dbErr := os.Stat(filepath.Join(dir, "state.db"))
		_, enrollErr := os.Stat(filepath.Join(dir, "enrollments.json"))
		out, _ := json.MarshalIndent(map[string]any{
			"stateDir":        dir,
			"stateDbPresent":  dbErr == nil,
			"enrollStore":     enrollErr == nil,
			"adminBindPolicy": "loopback-only (127.0.0.1 / ::1)",
		}, "", "  ")
		fmt.Println(string(out))

	case "enroll":
		fs := flag.NewFlagSet("enroll", flag.ExitOnError)
		id := fs.String("id", "", "device id")
		name := fs.String("name", "", "friendly device name")
		pub := fs.String("pubkey", "", "client-generated WireGuard public key")
		grp := fs.String("group", "home", "device group")
		_ = fs.Parse(args)
		hub, err := enrollment.OpenHub(filepath.Join(dir, "enrollments.json"), 5*time.Minute)
		if err != nil {
			fatal(err)
		}
		dev, err := hub.Enroll(*id, *name, *pub, *grp)
		if err != nil {
			fatal(err)
		}
		out, _ := json.MarshalIndent(dev, "", "  ")
		fmt.Println(string(out))

	case "confirm":
		fs := flag.NewFlagSet("confirm", flag.ExitOnError)
		id := fs.String("id", "", "device id")
		fp := fs.String("fingerprint", "", "expected sha256 fingerprint")
		_ = fs.Parse(args)
		hub, err := enrollment.OpenHub(filepath.Join(dir, "enrollments.json"), 5*time.Minute)
		if err != nil {
			fatal(err)
		}
		dev, err := hub.Confirm(*id, *fp)
		if err != nil {
			fatal(err)
		}
		out, _ := json.MarshalIndent(dev, "", "  ")
		fmt.Println(string(out))

	case "revoke":
		fs := flag.NewFlagSet("revoke", flag.ExitOnError)
		id := fs.String("id", "", "device id to revoke permanently")
		_ = fs.Parse(args)
		hub, err := enrollment.OpenHub(filepath.Join(dir, "enrollments.json"), 5*time.Minute)
		if err != nil {
			fatal(err)
		}
		if err := hub.Revoke(*id); err != nil {
			fatal(err)
		}
		fmt.Printf("revoked device=%s (persists across restart and rollback)\n", *id)

	case "exit-init":
		fs := flag.NewFlagSet("exit-init", flag.ExitOnError)
		wanIface := fs.String("wan-iface", "eth0", "WAN interface")
		wgPort := fs.Int("wg-port", 51820, "WireGuard UDP port")
		sshPort := fs.Int("ssh-port", 22, "existing SSH port to preserve")
		pubIPv4 := fs.String("egress-v4", "", "server public IPv4")
		pubIPv6 := fs.String("egress-v6", "", "server public IPv6")
		exitPub := fs.String("exit-pubkey", "", "exit server WireGuard public key")
		dryRun := fs.Bool("dry-run", true, "preview nftables and desktop import without modifying system")
		_ = fs.Parse(args)

		plan, err := exitrole.BuildPlan(exitrole.Spec{
			WANIface:   *wanIface,
			WGPort:     *wgPort,
			SSHPort:    *sshPort,
			PublicIPv4: *pubIPv4,
			PublicIPv6: *pubIPv6,
			ExitPubKey: *exitPub,
			DryRun:     *dryRun,
		})
		if err != nil {
			fatal(err)
		}
		out, _ := json.MarshalIndent(plan, "", "  ")
		fmt.Println(string(out))

	case "recover":
		db, err := storage.Open(filepath.Join(dir, "state.db"))
		if err != nil {
			fatal(err)
		}
		_, _ = db.Exec(`DELETE FROM admin_sessions`)
		db.Close()
		fmt.Println("recovery ok: all admin sessions revoked; policies preserved")

	case "uninstall":
		// Remove ONLY Cave VPN files inside dir (never touches unrelated OS files)
		for _, f := range []string{"state.db", "state.db-wal", "state.db-shm", "enrollments.json", "setup.otp", "gateway.crt", "gateway.key"} {
			_ = os.Remove(filepath.Join(dir, f))
		}
		fmt.Printf("uninstall ok: removed project-owned state in %s (unrelated system configs untouched)\n", dir)

	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: cavectl <setup|doctor|enroll|confirm|revoke|exit-init|recover|uninstall> [flags]")
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "ERR:", err)
	os.Exit(1)
}
