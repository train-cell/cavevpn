package windows

import (
	"encoding/binary"
	"unicode/utf8"
)

// parseWifi reads WLAN_CONNECTION_ATTRIBUTES: the network name, and whether the
// network is protected.
func parseWifi(b []byte) (name string, secured *bool) {
	const (
		ssidLen  = 8 + 512 // state, mode and the profile name come first
		ssid     = ssidLen + 4
		security = ssid + 32 + 4 + 8 + 4 + 4 + 4 + 4 + 4
	)
	if len(b) < security+4 {
		return "", nil
	}
	if n := binary.LittleEndian.Uint32(b[ssidLen:]); n <= 32 {
		if s := string(b[ssid : ssid+n]); utf8.ValidString(s) {
			name = s
		}
	}
	on := binary.LittleEndian.Uint32(b[security:]) != 0
	return name, &on
}
