// Package wgconf parses WireGuard profiles with a strictly restricted grammar
// (P04-02, E04-01, E04-02): allowlisted keys only, zero executable hooks
// (PreUp/PostUp/PreDown/PostDown rejected), strict Base64 32-byte key format,
// CIDR and endpoint validation, 1 MiB size cap, and sanitized metadata preview
// that NEVER exposes raw config or private keys to DOM/logs.
package wgconf

import (
	"encoding/base64"
	"fmt"
	"net"
	"strconv"
	"strings"
)

const MaxImportBytes = 1024 * 1024 // 1 MiB (BE-03)

type Peer struct {
	PublicKey           string   `json:"publicKey"`
	PresharedKey        string   `json:"-"` // never serialized into UI preview
	HasPresharedKey     bool     `json:"hasPresharedKey"`
	Endpoint            string   `json:"endpoint"`
	AllowedIPs          []string `json:"allowedIps"`
	PersistentKeepalive int      `json:"persistentKeepalive,omitempty"`
}

type Profile struct {
	PrivateKey string   `json:"-"` // NEVER serialized to preview/JSON
	Addresses  []string `json:"addresses"`
	DNS        []string `json:"dns,omitempty"`
	MTU        int      `json:"mtu,omitempty"`
	ListenPort int      `json:"listenPort,omitempty"`
	Peers      []Peer   `json:"peers"`
}

// Preview is the safe metadata projection sent to the UI wizard (UI-07).
type Preview struct {
	HasIPv4       bool     `json:"hasIpv4"`
	HasIPv6       bool     `json:"hasIpv6"`
	DNSConfigured bool     `json:"dnsConfigured"`
	PeerCount     int      `json:"peerCount"`
	HasPreshared  bool     `json:"hasPresharedKey"`
	FullTunnelV4  bool     `json:"fullTunnelV4"`
	FullTunnelV6  bool     `json:"fullTunnelV6"`
	MTU           int      `json:"mtu,omitempty"`
	Warnings      []string `json:"warnings,omitempty"`
}

var allowedInterfaceKeys = map[string]bool{
	"privatekey": true,
	"address":    true,
	"listenport": true,
	"dns":        true,
	"mtu":        true,
}

var allowedPeerKeys = map[string]bool{
	"publickey":           true,
	"presharedkey":        true,
	"endpoint":            true,
	"allowedips":          true,
	"persistentkeepalive": true,
}

var forbiddenHooks = map[string]bool{
	"preup": true, "postup": true, "predown": true, "postdown": true,
	"table": true, "saveconfig": true,
}

func validateWGKey(val string) error {
	b, err := base64.StdEncoding.DecodeString(val)
	if err != nil || len(b) != 32 {
		return fmt.Errorf("invalid WireGuard 32-byte base64 key")
	}
	return nil
}

// Parse strictly validates a WireGuard config text. Error messages never echo
// raw config lines or private key bytes (E04-01).
func Parse(text string) (Profile, error) {
	var p Profile
	if len(text) == 0 {
		return p, fmt.Errorf("empty profile")
	}
	if len(text) > MaxImportBytes {
		return p, fmt.Errorf("profile exceeds %d byte limit", MaxImportBytes)
	}

	section := ""
	seenInterface := false
	seenPrivKey := false
	lineNo := 0

	for _, raw := range strings.Split(text, "\n") {
		lineNo++
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			sec := strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			switch sec {
			case "interface":
				if seenInterface {
					return Profile{}, fmt.Errorf("line %d: duplicate [Interface] section", lineNo)
				}
				seenInterface = true
				section = "interface"
			case "peer":
				section = "peer"
				p.Peers = append(p.Peers, Peer{})
			default:
				return Profile{}, fmt.Errorf("line %d: unsupported section", lineNo)
			}
			continue
		}

		kv := strings.SplitN(line, "=", 2)
		if len(kv) != 2 {
			return Profile{}, fmt.Errorf("line %d: malformed directive", lineNo)
		}
		k := strings.ToLower(strings.TrimSpace(kv[0]))
		v := strings.TrimSpace(kv[1])

		if forbiddenHooks[k] {
			return Profile{}, fmt.Errorf("line %d: forbidden executable/system directive %q rejected", lineNo, k)
		}

		switch section {
		case "interface":
			if !allowedInterfaceKeys[k] {
				return Profile{}, fmt.Errorf("line %d: unsupported [Interface] key %q", lineNo, k)
			}
			switch k {
			case "privatekey":
				if seenPrivKey {
					return Profile{}, fmt.Errorf("line %d: duplicate PrivateKey", lineNo)
				}
				if err := validateWGKey(v); err != nil {
					return Profile{}, fmt.Errorf("line %d: %w", lineNo, err)
				}
				p.PrivateKey = v
				seenPrivKey = true
			case "address":
				for _, part := range strings.Split(v, ",") {
					part = strings.TrimSpace(part)
					if _, _, err := net.ParseCIDR(part); err != nil {
						return Profile{}, fmt.Errorf("line %d: invalid Interface Address CIDR", lineNo)
					}
					p.Addresses = append(p.Addresses, part)
				}
			case "dns":
				for _, part := range strings.Split(v, ",") {
					part = strings.TrimSpace(part)
					if net.ParseIP(part) == nil {
						return Profile{}, fmt.Errorf("line %d: invalid DNS IP", lineNo)
					}
					p.DNS = append(p.DNS, part)
				}
			case "mtu":
				mtu, err := strconv.Atoi(v)
				if err != nil || mtu < 1280 || mtu > 1500 {
					return Profile{}, fmt.Errorf("line %d: MTU out of safe range (1280..1500)", lineNo)
				}
				p.MTU = mtu
			case "listenport":
				port, err := strconv.Atoi(v)
				if err != nil || port < 1 || port > 65535 {
					return Profile{}, fmt.Errorf("line %d: invalid ListenPort", lineNo)
				}
				p.ListenPort = port
			}
		case "peer":
			if !allowedPeerKeys[k] {
				return Profile{}, fmt.Errorf("line %d: unsupported [Peer] key %q", lineNo, k)
			}
			cur := &p.Peers[len(p.Peers)-1]
			switch k {
			case "publickey":
				if cur.PublicKey != "" {
					return Profile{}, fmt.Errorf("line %d: duplicate Peer PublicKey", lineNo)
				}
				if err := validateWGKey(v); err != nil {
					return Profile{}, fmt.Errorf("line %d: %w", lineNo, err)
				}
				cur.PublicKey = v
			case "presharedkey":
				if err := validateWGKey(v); err != nil {
					return Profile{}, fmt.Errorf("line %d: invalid PresharedKey", lineNo)
				}
				cur.PresharedKey = v
				cur.HasPresharedKey = true
			case "endpoint":
				host, portStr, err := net.SplitHostPort(v)
				if err != nil || host == "" {
					return Profile{}, fmt.Errorf("line %d: invalid Endpoint host:port", lineNo)
				}
				port, perr := strconv.Atoi(portStr)
				if perr != nil || port < 1 || port > 65535 {
					return Profile{}, fmt.Errorf("line %d: invalid Endpoint port", lineNo)
				}
				cur.Endpoint = v
			case "allowedips":
				for _, part := range strings.Split(v, ",") {
					part = strings.TrimSpace(part)
					if _, _, err := net.ParseCIDR(part); err != nil {
						return Profile{}, fmt.Errorf("line %d: invalid AllowedIPs CIDR", lineNo)
					}
					cur.AllowedIPs = append(cur.AllowedIPs, part)
				}
			case "persistentkeepalive":
				ka, err := strconv.Atoi(v)
				if err != nil || ka < 0 || ka > 3600 {
					return Profile{}, fmt.Errorf("line %d: invalid PersistentKeepalive", lineNo)
				}
				cur.PersistentKeepalive = ka
			}
		default:
			return Profile{}, fmt.Errorf("line %d: directive outside section", lineNo)
		}
	}

	if !seenPrivKey {
		return Profile{}, fmt.Errorf("missing required PrivateKey in [Interface]")
	}
	if len(p.Peers) == 0 {
		return Profile{}, fmt.Errorf("at least one [Peer] section is required")
	}
	for i, peer := range p.Peers {
		if peer.PublicKey == "" {
			return Profile{}, fmt.Errorf("peer %d missing PublicKey", i)
		}
		if len(peer.AllowedIPs) == 0 {
			return Profile{}, fmt.Errorf("peer %d missing AllowedIPs", i)
		}
	}
	return p, nil
}

// BuildPreview extracts ONLY safe non-secret metadata for UI display (UI-07).
func BuildPreview(p Profile) Preview {
	pr := Preview{
		DNSConfigured: len(p.DNS) > 0,
		PeerCount:     len(p.Peers),
		MTU:           p.MTU,
	}
	for _, a := range p.Addresses {
		ip, _, err := net.ParseCIDR(a)
		if err == nil {
			if ip.To4() != nil {
				pr.HasIPv4 = true
			} else {
				pr.HasIPv6 = true
			}
		}
	}
	for _, peer := range p.Peers {
		if peer.HasPresharedKey {
			pr.HasPreshared = true
		}
		for _, cidr := range peer.AllowedIPs {
			if cidr == "0.0.0.0/0" {
				pr.FullTunnelV4 = true
			}
			if cidr == "::/0" {
				pr.FullTunnelV6 = true
			}
		}
		if peer.Endpoint != "" {
			host, _, _ := net.SplitHostPort(peer.Endpoint)
			if net.ParseIP(host) == nil {
				pr.Warnings = append(pr.Warnings, "endpoint uses hostname instead of explicit IP (bootstrap DNS required)")
			}
		}
	}
	if !pr.HasIPv6 || !pr.FullTunnelV6 {
		pr.Warnings = append(pr.Warnings, "IPv6 not covered by exit profile; strict mode will block IPv6 to prevent leaks")
	}
	return pr
}
