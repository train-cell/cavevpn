//go:build linux

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/google/nftables"
	"github.com/vishvananda/netlink"
)

// state describes everything an adapter could have touched, so that a test can
// compare the machine before the first connection and after complete removal.
func state([]string) error {
	out := map[string][]string{}
	add := func(k, v string) { out[k] = append(out[k], v) }

	links, err := netlink.LinkList()
	if err != nil {
		return err
	}
	for _, l := range links {
		add("links", fmt.Sprint(l.Attrs().Name, " ", l.Type(), " ", l.Attrs().MTU, " ", l.Attrs().Alias))
	}
	for _, fam := range []int{netlink.FAMILY_V4, netlink.FAMILY_V6} {
		rules, err := netlink.RuleList(fam)
		if err != nil {
			return err
		}
		for _, r := range rules {
			add("rules", fmt.Sprint(fam, " ", r.Priority, " ", r.Table, " ", r.Mark, " ", r.Dst))
		}
		routes, err := netlink.RouteListFiltered(fam, &netlink.Route{Table: 0}, netlink.RT_FILTER_TABLE)
		if err != nil {
			return err
		}
		for _, r := range routes {
			if r.Table != 255 { // the kernel's own table changes with leases
				add("routes", fmt.Sprint(fam, " ", r.Table, " ", r.Dst, " ", r.Gw, " ", r.LinkIndex, " ", r.Protocol))
			}
		}
	}
	c, err := nftables.New()
	if err != nil {
		return err
	}
	tables, err := c.ListTables()
	if err != nil {
		return err
	}
	for _, t := range tables {
		add("tables", fmt.Sprint(t.Family, " ", t.Name))
	}
	for _, f := range []string{"/etc/resolv.conf", "/proc/sys/net/ipv4/conf/all/src_valid_mark", "/proc/sys/net/ipv4/ip_forward"} {
		b, _ := os.ReadFile(f)
		target, _ := os.Readlink(f)
		sum := sha256.Sum256(b)
		add("files", fmt.Sprint(f, " ", target, " ", hex.EncodeToString(sum[:6])))
	}
	for _, dir := range []string{"/etc/NetworkManager/system-connections", "/run/NetworkManager/system-connections", "/var/lib/cavevpn/guard", "/etc/systemd/system"} {
		_ = filepath.Walk(dir, func(p string, i os.FileInfo, err error) error {
			if err == nil && !i.IsDir() {
				add("entries", p)
			}
			return nil
		})
	}
	for _, v := range out {
		sort.Strings(v)
	}
	keys := make([]string, 0, len(out))
	for k := range out {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Printf("%s:\n  %s\n", k, strings.Join(out[k], "\n  "))
	}
	return nil
}
