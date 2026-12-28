package api

import (
	"bufio"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/train-cell/cavevpn/internal/gatewaystore"
	"github.com/train-cell/cavevpn/internal/netstate"
)

// Explanation tells which rule decides about a name. The name itself is not
// repeated, stored or logged.
type Explanation struct {
	ProfileID string `json:"profileId"`
	Blocked   bool   `json:"blocked"`
	// Category is the filter that decided, "own" for the owner's list, or
	// empty when no filter knows the name.
	Category string `json:"category"`
	// Match is the entry of the list, which may be a parent of the name.
	Match string `json:"match"`
	// ExceptionID is set when a temporary exception lets the name through.
	ExceptionID string `json:"exceptionId"`
	// CanExcept says whether an exception is possible at all.
	CanExcept bool `json:"canExcept"`
}

// explain reads the same lists in the same order as the resolver.
func (s *Server) explain(c *call) (any, error) {
	var q struct {
		Domain    string `json:"domain"`
		ProfileID string `json:"profileId"`
	}
	if err := c.into(&q); err != nil {
		return nil, err
	}
	domain, ok := netstate.CanonicalDomain(q.Domain)
	if !ok {
		return nil, refuse("INVALID_REQUEST", "domain")
	}
	var p netstate.Policy
	if err := s.Store.Do(c.Context(), func(t *gatewaystore.Tx) (err error) {
		p, err = t.ActivePolicy()
		p = p.WithoutExpired(t.Now())
		return err
	}); err != nil {
		return nil, missing(err, "policy")
	}
	pr := p.ProfileByID(q.ProfileID)
	if pr == nil {
		return nil, refuse("NOT_FOUND", "profile")
	}
	names := []string{domain}
	for rest := domain; ; {
		_, parent, ok := strings.Cut(rest, ".")
		if !ok {
			break
		}
		names, rest = append(names, parent), parent
	}
	out := Explanation{ProfileID: pr.ID}
	for _, zone := range pr.Zones() {
		if !pr.Combined {
			for _, e := range p.Exceptions {
				if e.Category == zone && slices.Contains(names, e.Domain) {
					out.Category, out.Match, out.ExceptionID = zone, e.Domain, e.ID
					return out, nil
				}
			}
		}
		match := ""
		if zone == netstate.OwnBlocks {
			for _, n := range names {
				if slices.Contains(p.Blocked, n) {
					match = n
					break
				}
			}
		} else {
			var err error
			if match, err = findIn(filepath.Join(s.Filters, netstate.ZoneFile(zone)), names); err != nil {
				return nil, err
			}
		}
		if match != "" {
			out.Blocked, out.Category, out.Match = true, zone, match
			out.CanExcept = !pr.Combined && zone != "malware" && zone != netstate.OwnBlocks
			return out, nil
		}
	}
	return out, nil
}

// findIn returns the most specific entry of a filter file among some names.
func findIn(file string, names []string) (string, error) {
	f, err := os.Open(file)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	best := len(names)
	for r := bufio.NewScanner(f); r.Scan(); {
		name, rest, ok := strings.Cut(r.Text(), " ")
		if !ok || rest != "CNAME ." {
			continue
		}
		if i := slices.Index(names, name); i >= 0 && i < best {
			best = i
		}
	}
	if best == len(names) {
		return "", nil
	}
	return names[best], nil
}
