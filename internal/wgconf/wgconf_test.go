package wgconf

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func key() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.StdEncoding.EncodeToString(b)
}

func file(iface, peer string) string {
	return "[Interface]\nPrivateKey = " + key() + "\nAddress = 10.7.0.2/32, fd00::2\n" + iface + "\n[Peer]\nPublicKey = " + key() + "\nEndpoint = vpn.example.com:51820\nAllowedIPs = 0.0.0.0/0, ::/0\n" + peer
}

func TestAcceptsOrdinaryFiles(t *testing.T) {
	c, p := Parse([]byte("\xef\xbb\xbf" + strings.ReplaceAll(file("DNS = 10.7.0.1, fd00::1, home.lan # comment\nMTU=1420\nListenPort = 51820", "PresharedKey = "+key()+"\nPersistentKeepalive = 25\n"), "\n", "\r\n")))
	if len(p) > 0 {
		t.Fatalf("problems %v", p)
	}
	if len(c.Addresses) != 2 || c.Addresses[1].Bits() != 128 || len(c.DNS) != 2 || c.MTU != 1420 || c.Keepalive != 25 || c.PresharedKey == nil || c.Endpoint != "vpn.example.com:51820" || len(c.AllowedIPs) != 2 {
		t.Fatalf("%+v", c)
	}
	if !reflect.DeepEqual(c.Ignored, []string{"SEARCH_DOMAIN_IGNORED", "LISTEN_PORT_IGNORED"}) {
		t.Fatalf("ignored %v", c.Ignored)
	}
}

func TestEveryProblemHasItsOwnCode(t *testing.T) {
	ok := file("", "")
	for name, tc := range map[string]struct {
		text string
		want Problem
	}{
		"empty":              {"  \n", Problem{"file", Empty, 0}},
		"too large":          {strings.Repeat("#", MaxBytes+1), Problem{"file", TooLarge, 0}},
		"binary":             {"[Interface]\x00", Problem{"file", NotText, 0}},
		"command":            {file("PostUp = touch /tmp/x", ""), Problem{"PostUp", Forbidden, 4}},
		"command, odd case":  {file("  pOsTuP=touch /tmp/x", ""), Problem{"PostUp", Forbidden, 4}},
		"own routes":         {file("Table = off", ""), Problem{"Table", Forbidden, 4}},
		"unknown":            {file("Sneaky = 1", ""), Problem{"directive", Unknown, 4}},
		"unknown section":    {ok + "[Script]\nrun = x\n", Problem{"section", Section, 9}},
		"no equals sign":     {file("PrivateKey", ""), Problem{"line", Malformed, 4}},
		"wrong section":      {file("AllowedIPs = 0.0.0.0/0", ""), Problem{"AllowedIPs", Malformed, 4}},
		"before a section":   {"MTU = 1420\n" + ok, Problem{"MTU", Malformed, 1}},
		"two keys":           {file("PrivateKey = "+key(), ""), Problem{"PrivateKey", Duplicate, 4}},
		"two interfaces":     {ok + "[Interface]\n", Problem{"Interface", Duplicate, 9}},
		"two peers":          {ok + "[Peer]\nPublicKey = " + key() + "\nEndpoint = 1.2.3.4:1\nAllowedIPs = 10.0.0.0/8\n", Problem{"Peer", Peers, 9}},
		"short key":          {file("", "PresharedKey = AAAA"), Problem{"PresharedKey", BadKey, 9}},
		"zero key":           {file("", "PresharedKey = "+base64.StdEncoding.EncodeToString(make([]byte, 32))), Problem{"PresharedKey", BadKey, 9}},
		"DNS not an address": {file("DNS = 10.0.0", ""), Problem{"DNS", BadAddress, 4}},
		"MTU too small":      {file("MTU = 500", ""), Problem{"MTU", BadNumber, 4}},
		"empty value":        {file("MTU =", ""), Problem{"MTU", Missing, 4}},
		"no endpoint":        {strings.Replace(ok, "Endpoint", "#", 1), Problem{"Endpoint", Missing, 0}},
		"endpoint path":      {strings.Replace(ok, "vpn.example.com:51820", "https://vpn.example.com/x:1", 1), Problem{"Endpoint", BadEndpoint, 7}},
		"endpoint port":      {strings.Replace(ok, ":51820", ":70000", 1), Problem{"Endpoint", BadEndpoint, 7}},
		"cut off":            {ok[:strings.Index(ok, "[Peer]")], Problem{"Peer", Missing, 0}},
		"bad prefix":         {strings.Replace(ok, "0.0.0.0/0", "0.0.0.0/33", 1), Problem{"AllowedIPs", BadAddress, 8}},
	} {
		c, p := Parse([]byte(tc.text))
		if len(p) != 1 || p[0] != tc.want {
			t.Errorf("%s: %v, want %v", name, p, tc.want)
		}
		if !reflect.DeepEqual(c, Config{}) {
			t.Errorf("%s: half a configuration came back", name)
		}
	}
	// All problems at once, so a person does not fix them one by one.
	if _, p := Parse([]byte(file("PostUp = x\nMTU = 1\nWhat = 2", "PersistentKeepalive = -1"))); len(p) != 4 {
		t.Errorf("%v", p)
	}
	if _, p := Parse([]byte(file(strings.Repeat("What = 2\n", 5000), ""))); len(p) != maxProblems {
		t.Errorf("%d problems", len(p))
	}
}

func FuzzParse(f *testing.F) {
	f.Add(file("DNS = 1.1.1.1", ""))
	f.Add("[Interface]\nPostUp = secret-command\n[Peer]\n")
	f.Fuzz(func(t *testing.T, s string) {
		c, p := Parse([]byte(s))
		if len(p) == 0 && (c.PrivateKey == Key{} || c.PublicKey == Key{} || !ValidEndpoint(c.Endpoint) || len(c.Addresses) == 0 || len(c.AllowedIPs) == 0) {
			t.Fatal("an incomplete configuration was accepted")
		}
		known := map[string]bool{"file": true, "section": true, "directive": true, "line": true, "Interface": true, "Peer": true}
		for _, n := range names {
			known[n] = true
		}
		for _, x := range p {
			if !known[x.Field] {
				t.Fatal("a problem repeats text from the file")
			}
		}
		if s := fmt.Sprintf("%v %+v %#v", c.PrivateKey, c.PrivateKey, c.PrivateKey); s != "(key) (key) (key)" {
			t.Fatal("a key can be printed")
		}
	})
}
