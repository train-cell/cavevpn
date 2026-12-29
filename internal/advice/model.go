package advice

import (
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
)

// ValidURL accepts only a program on this computer: http, the number of a
// loopback address, and a port. A name is refused, also localhost, because
// whoever answers for names could send the question elsewhere.
func ValidURL(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		return false
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.ParseUint(p, 10, 16); err != nil || n == 0 {
			return false
		}
	}
	a, err := netip.ParseAddr(u.Hostname())
	return err == nil && a.IsLoopback() && !a.Is4In6() && a.Zone() == ""
}

var name = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,99}$`)

// ValidName accepts the names that programs give to their models.
func ValidName(s string) bool { return name.MatchString(s) }
