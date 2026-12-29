package updates

import (
	"cmp"
	"strconv"
	"strings"
)

// version is major.minor.patch with an optional pre-release, as in 1.2.0-rc.1.
type version struct {
	number [3]uint64
	pre    []string
}

func parseVersion(text string) (version, bool) {
	var v version
	core, pre, hasPre := strings.Cut(text, "-")
	parts := strings.Split(core, ".")
	if len(text) > 40 || len(parts) != 3 {
		return v, false
	}
	for i, p := range parts {
		n, err := strconv.ParseUint(p, 10, 32)
		if err != nil || strconv.FormatUint(n, 10) != p {
			return v, false
		}
		v.number[i] = n
	}
	if !hasPre {
		return v, true
	}
	v.pre = strings.Split(pre, ".")
	for _, p := range v.pre {
		if p == "" || strings.Trim(p, "0123456789abcdefghijklmnopqrstuvwxyz") != "" {
			return v, false
		}
	}
	return v, true
}

// compare orders versions like Semantic Versioning: 1.0.0-rc.1 comes before
// 1.0.0.
func (v version) compare(o version) int {
	for i := range v.number {
		if c := cmp.Compare(v.number[i], o.number[i]); c != 0 {
			return c
		}
	}
	if len(v.pre) == 0 || len(o.pre) == 0 {
		return cmp.Compare(len(o.pre), len(v.pre))
	}
	for i := 0; i < len(v.pre) && i < len(o.pre); i++ {
		a, aErr := strconv.ParseUint(v.pre[i], 10, 64)
		b, bErr := strconv.ParseUint(o.pre[i], 10, 64)
		var c int
		switch {
		case aErr == nil && bErr == nil:
			c = cmp.Compare(a, b)
		case aErr == nil:
			c = -1
		case bErr == nil:
			c = 1
		default:
			c = strings.Compare(v.pre[i], o.pre[i])
		}
		if c != 0 {
			return c
		}
	}
	return cmp.Compare(len(v.pre), len(o.pre))
}

func newer(a, b string) bool {
	x, okX := parseVersion(a)
	y, okY := parseVersion(b)
	return okX && okY && x.compare(y) > 0
}

// released tells whether a program knows which version it is. A build without
// one calls itself 0.0.0-dev.
func released(text string) bool {
	v, ok := parseVersion(text)
	return ok && v.number != [3]uint64{}
}
