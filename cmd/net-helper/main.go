// net-helper is the narrow privileged helper (P08-02, section 3):
// Local Unix domain socket with OS peer-credential verification (SO_PEERCRED /
// LOCAL_PEERCRED) and a closed allowlist of WireGuard, nftables, and route
// actions executed via exec.Command (NO HTTP, NO shell, NO arbitrary files).
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"strings"
	"syscall"

	"github.com/train-cell/cavevpn/internal/ipc"
)

var (
	safeIface = regexp.MustCompile(`^[a-zA-Z0-9_-]{2,15}$`)
	safeKey   = regexp.MustCompile(`^[A-Za-z0-9+/]{42,43}=$`)
)

type ActionPayload struct {
	Iface   string `json:"iface,omitempty"`
	Stdin   string `json:"stdin,omitempty"`
	PeerKey string `json:"peerKey,omitempty"`
	CIDR    string `json:"cidr,omitempty"`
	Table   string `json:"table,omitempty"`
}

func execDirect(stdin string, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	return buf.String(), err
}

func dispatch(run func(string, string, ...string) (string, error), cmd string, raw json.RawMessage) (json.RawMessage, string, bool) {
	var p ActionPayload
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, "PROFILE_UNSUPPORTED", false
		}
	}
	var (
		out string
		err error
		mut bool
	)
	switch cmd {
	case "net.nftCheck":
		if p.Stdin == "" || !strings.Contains(p.Stdin, "cavevpn") {
			return nil, "PROFILE_UNSUPPORTED", false
		}
		out, err = run(p.Stdin, "nft", "--check", "-f", "-")
	case "net.nftApply":
		if p.Stdin == "" || !strings.Contains(p.Stdin, "cavevpn") {
			return nil, "PROFILE_UNSUPPORTED", false
		}
		if _, cerr := run(p.Stdin, "nft", "--check", "-f", "-"); cerr != nil {
			return nil, "PROFILE_UNSUPPORTED", false
		}
		out, err = run(p.Stdin, "nft", "-f", "-")
		mut = true
	case "net.wgSetConf":
		if !safeIface.MatchString(p.Iface) || p.Stdin == "" {
			return nil, "PROFILE_UNSUPPORTED", false
		}
		out, err = run(p.Stdin, "wg", "setconf", p.Iface, "/dev/stdin")
		mut = true
	case "net.wgRemovePeer":
		if !safeIface.MatchString(p.Iface) || !safeKey.MatchString(p.PeerKey) {
			return nil, "PROFILE_UNSUPPORTED", false
		}
		out, err = run("", "wg", "set", p.Iface, "peer", p.PeerKey, "remove")
		mut = true
	case "net.routeAdd":
		if !safeIface.MatchString(p.Iface) {
			return nil, "PROFILE_UNSUPPORTED", false
		}
		if _, _, perr := net.ParseCIDR(p.CIDR); perr != nil {
			return nil, "PROFILE_UNSUPPORTED", false
		}
		out, err = run("", "ip", "route", "replace", p.CIDR, "dev", p.Iface)
		mut = true
	case "net.routeDel":
		if !safeIface.MatchString(p.Iface) {
			return nil, "PROFILE_UNSUPPORTED", false
		}
		if _, _, perr := net.ParseCIDR(p.CIDR); perr != nil {
			return nil, "PROFILE_UNSUPPORTED", false
		}
		out, err = run("", "ip", "route", "del", p.CIDR, "dev", p.Iface)
		mut = true
	default:
		return nil, "PERMISSION_DENIED", false
	}
	if err != nil {
		return nil, "AGENT_UNREACHABLE", false
	}
	res, _ := json.Marshal(map[string]string{"output": strings.TrimSpace(out)})
	return res, "", mut
}

func main() {
	sock := os.Getenv("CAVEVPN_NETHELPER_SOCK")
	if sock == "" {
		sock = "/run/cavevpn/net-helper.sock"
	}
	allow := []string{
		"net.nftCheck", "net.nftApply", "net.wgSetConf",
		"net.wgRemovePeer", "net.routeAdd", "net.routeDel",
	}
	srv, err := ipc.Serve(sock, allow, func(_ ipc.PeerCred, cmd string, payload json.RawMessage) (json.RawMessage, string, bool) {
		return dispatch(execDirect, cmd, payload)
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "net-helper listen:", err)
		os.Exit(1)
	}
	fmt.Fprintln(os.Stdout, "net-helper listening on", sock)
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	srv.Close()
}
