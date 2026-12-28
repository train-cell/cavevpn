package linux

import (
	"encoding/binary"
	"syscall"
	"unicode/utf8"

	"github.com/mdlayher/genetlink"
	"github.com/mdlayher/netlink"
	"golang.org/x/sys/unix"
)

func unixParse(b []byte) ([]syscall.NetlinkMessage, error) { return syscall.ParseNetlinkMessage(b) }

// genPID reads which process made a firewall transaction.
func genPID(b []byte) uint32 {
	const genProcPID = 2 // NFTA_GEN_PROC_PID
	ad, err := netlink.NewAttributeDecoder(b)
	if err != nil {
		return 0
	}
	ad.ByteOrder = binary.BigEndian
	for ad.Next() {
		if ad.Type() == genProcPID {
			return ad.Uint32()
		}
	}
	return 0
}

// wifiNetwork asks the wireless driver directly, so it works with any network
// manager. The name is for display and is never stored.
func wifiNetwork(link int) (name string, secured *bool) {
	c, err := genetlink.Dial(nil)
	if err != nil {
		return "", nil
	}
	defer c.Close()
	fam, err := c.GetFamily(unix.NL80211_GENL_NAME)
	if err != nil {
		return "", nil
	}
	ae := netlink.NewAttributeEncoder()
	ae.Uint32(unix.NL80211_ATTR_IFINDEX, uint32(link))
	req, err := ae.Encode()
	if err != nil {
		return "", nil
	}
	if msgs, err := c.Execute(genetlink.Message{Header: genetlink.Header{Command: unix.NL80211_CMD_GET_INTERFACE}, Data: req}, fam.ID, netlink.Request); err == nil {
		for _, m := range msgs {
			if s := parseSSID(m.Data); s != "" {
				name = s
			}
		}
	}
	if msgs, err := c.Execute(genetlink.Message{Header: genetlink.Header{Command: unix.NL80211_CMD_GET_SCAN}, Data: req}, fam.ID, netlink.Request|netlink.Dump); err == nil {
		for _, m := range msgs {
			if joined, private := parseBSS(m.Data); joined {
				secured = &private
			}
		}
	}
	return name, secured
}

func parseSSID(b []byte) string {
	ad, err := netlink.NewAttributeDecoder(b)
	if err != nil {
		return ""
	}
	for ad.Next() {
		if ad.Type() == unix.NL80211_ATTR_SSID {
			if s := ad.Bytes(); utf8.Valid(s) {
				return string(s)
			}
		}
	}
	return ""
}

// parseBSS reports whether this is the access point in use, and whether it asks
// for a key.
func parseBSS(b []byte) (joined, private bool) {
	ad, err := netlink.NewAttributeDecoder(b)
	if err != nil {
		return false, false
	}
	for ad.Next() {
		if ad.Type() != unix.NL80211_ATTR_BSS {
			continue
		}
		ad.Nested(func(n *netlink.AttributeDecoder) error {
			for n.Next() {
				switch n.Type() {
				case unix.NL80211_BSS_STATUS:
					joined = n.Uint32() == unix.NL80211_BSS_STATUS_ASSOCIATED
				case unix.NL80211_BSS_CAPABILITY:
					const privacy = 1 << 4
					private = n.Uint16()&privacy != 0
				}
			}
			return nil
		})
	}
	return joined, private
}
