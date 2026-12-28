//go:build linux

package nethelper

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/train-cell/cavevpn/internal/netstate"
)

func systemctl(ctx context.Context, args ...string) error {
	l := &Linux{children: map[int]bool{}}
	_, err := l.run(ctx, "", ctlProgram, append([]string{"--no-ask-password", "--quiet"}, args...)...)
	return err
}

func resolverUnit(slot int) string { return fmt.Sprintf("cavevpn-resolver@%d.service", slot) }

func (l *Linux) nsLink(slot int) string { return filepath.Join(l.dir.Run, "ns", strconv.Itoa(slot)) }
func (l *Linux) confFile(slot int) string {
	return filepath.Join(l.dir.Run, "dns", strconv.Itoa(slot)+".conf")
}
func (l *Linux) control(slot int) string {
	return filepath.Join(l.dir.DNSRun, strconv.Itoa(slot), "control.sock")
}

func (l *Linux) resolverFiles(slot int) netstate.ResolverFiles {
	state := filepath.Join(l.dir.DNSState, strconv.Itoa(slot))
	f := netstate.ResolverFiles{StateDir: state, FilterDir: l.dir.Filters, Control: l.control(slot), CABundle: caBundleFile, RootAnchor: filepath.Join(state, "root.key")}
	if up := l.host.Upstream; up.CAFile != "" {
		f.CABundle = up.CAFile
	}
	if up := l.host.Upstream; up.TrustAnchorFile != "" {
		f.RootAnchor, f.FixedRoot = up.TrustAnchorFile, true
	}
	return f
}

func (l *Linux) checkResolver(ctx context.Context, v netstate.View, p netstate.Profile) error {
	f := l.resolverFiles(p.Slot)
	if !f.FixedRoot {
		// The resolver's own copy may not exist before its first start.
		f.RootAnchor, f.FixedRoot = rootAnchorFile, true
	}
	f.StateDir = l.dir.Filters
	conf, err := v.Resolver(p, f)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Join(l.dir.Run, "dns"), "check-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(conf)
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	_, err = l.run(ctx, "", "/usr/sbin/unbound-checkconf", tmp.Name())
	return err
}

// Resolvers makes one resolver per profile run with the right settings. One
// that is already right keeps running, with its cache.
func (l *Linux) Resolvers(ctx context.Context, v netstate.View) error {
	if err := l.zones(v); err != nil {
		return err
	}
	var restart []string
	var running []netstate.Profile
	for _, p := range v.Policy.InUse() {
		conf, err := v.Resolver(p, l.resolverFiles(p.Slot))
		if err != nil {
			return err
		}
		where := "/proc/1/ns/net"
		if p.Mode == netstate.ModeExit {
			where = filepath.Join(nsDir, netstate.Namespace(v.Exits[p.ExitID].Slot))
		}
		have, _ := os.ReadFile(l.confFile(p.Slot))
		link, _ := os.Readlink(l.nsLink(p.Slot))
		if string(have) == conf && link == where && l.answers(p.Slot) {
			running = append(running, p)
			continue
		}
		if err := WriteFile(l.confFile(p.Slot), []byte(conf), 0o644); err != nil {
			return err
		}
		tmp := l.nsLink(p.Slot) + ".new"
		if err := errors.Join(removeFile(tmp), os.Symlink(where, tmp), os.Rename(tmp, l.nsLink(p.Slot))); err != nil {
			return err
		}
		restart = append(restart, resolverUnit(p.Slot))
	}
	l.mu.Lock()
	dirty := l.dirty
	l.dirty = map[string]bool{}
	l.mu.Unlock()
	if err := l.reload(running, dirty); err != nil {
		l.mu.Lock()
		for z := range dirty {
			l.dirty[z] = true
		}
		l.mu.Unlock()
		return err
	}
	if len(restart) == 0 {
		return nil
	}
	_ = systemctl(ctx, append([]string{"reset-failed"}, restart...)...) // it is an error when nothing had failed
	return systemctl(ctx, append([]string{"restart"}, restart...)...)
}

func (l *Linux) answers(slot int) bool {
	c, err := net.DialTimeout("unix", l.control(slot), time.Second)
	if err != nil {
		return false
	}
	return c.Close() == nil
}

// Exceptions rewrites the small lists and reloads only them.
func (l *Linux) Exceptions(_ context.Context, v netstate.View) error {
	if err := l.zones(v); err != nil {
		return err
	}
	l.mu.Lock()
	dirty := l.dirty
	l.dirty = map[string]bool{}
	l.mu.Unlock()
	return l.reload(v.Policy.InUse(), dirty)
}

func (l *Linux) reload(running []netstate.Profile, dirty map[string]bool) error {
	for _, p := range running {
		for _, z := range p.Zones() {
			for _, name := range []string{netstate.ZoneName(z), netstate.ExceptionName(z)} {
				if !dirty[name] {
					continue
				}
				if out, err := l.command(p.Slot, "auth_zone_reload "+name); err != nil || !strings.HasPrefix(out, "ok") {
					return fmt.Errorf("filter %s was not reloaded: %w", name, errors.Join(err, errors.New(strings.TrimSpace(out))))
				}
			}
		}
	}
	return nil
}

// zones writes the lists that come from the policy.
func (l *Linux) zones(v netstate.View) error {
	if err := l.missingZones(); err != nil {
		return err
	}
	if err := l.zone(netstate.ZoneFile(netstate.OwnBlocks), netstate.ZoneName(netstate.OwnBlocks), netstate.FilterZone(netstate.OwnBlocks, v.Policy.Blocked)); err != nil {
		return err
	}
	for _, c := range netstate.Categories {
		if err := l.zone(netstate.ExceptionFile(c), netstate.ExceptionName(c), netstate.ExceptionZone(c, v.Policy.Exceptions)); err != nil {
			return err
		}
	}
	return nil
}

// zone writes one file when its content changes and remembers to reload it.
func (l *Linux) zone(file, name, text string) error {
	path := filepath.Join(l.dir.Filters, file)
	if have, err := os.ReadFile(path); err == nil && string(have) == text {
		return nil
	}
	if err := WriteFile(path, []byte(text), 0o644); err != nil {
		return err
	}
	l.mu.Lock()
	l.dirty[name] = true
	l.mu.Unlock()
	return nil
}

// missingZones creates empty lists for files a resolver may name. It never
// touches one that exists, so a preview changes nothing in force.
func (l *Linux) missingZones() error {
	empty := map[string]string{netstate.ZoneFile(netstate.OwnBlocks): netstate.FilterZone(netstate.OwnBlocks, nil)}
	for _, c := range netstate.Categories {
		empty[netstate.ZoneFile(c)] = netstate.FilterZone(c, nil)
		empty[netstate.ExceptionFile(c)] = netstate.ExceptionZone(c, nil)
	}
	for file, text := range empty {
		path := filepath.Join(l.dir.Filters, file)
		if _, err := os.Stat(path); err == nil {
			continue
		}
		if err := WriteFile(path, []byte(text), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// WriteFilter replaces one filter list. Resolvers read it at the next step.
func (l *Linux) WriteFilter(_ context.Context, category string, domains []string) error {
	if err := WriteFile(filepath.Join(l.dir.Filters, netstate.ZoneFile(category)), []byte(netstate.FilterZone(category, domains)), 0o644); err != nil {
		return err
	}
	l.mu.Lock()
	l.dirty[netstate.ZoneName(category)] = true
	l.mu.Unlock()
	return nil
}

// command talks to a resolver over its own socket, without starting a program.
func (l *Linux) command(slot int, text string) (string, error) {
	c, err := net.DialTimeout("unix", l.control(slot), 2*time.Second)
	if err != nil {
		return "", err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(20 * time.Second)) // a long list takes a while
	if _, err := io.WriteString(c, "UBCT1 "+text+"\n"); err != nil {
		return "", err
	}
	b, err := io.ReadAll(io.LimitReader(c, 1<<20))
	return string(b), err
}

func (l *Linux) resolverStats(p netstate.Profile) ResolverStats {
	st := ResolverStats{ProfileID: p.ID}
	text, err := l.command(p.Slot, "stats_noreset")
	if err != nil {
		return st
	}
	var blocked uint64
	seen := false
	for sc := bufio.NewScanner(strings.NewReader(text)); sc.Scan(); {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if !ok {
			continue
		}
		n, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			continue
		}
		switch {
		case k == "total.num.queries":
			st.Queries, seen = &n, true
		case strings.HasPrefix(k, "num.rpz.action.") && strings.HasSuffix(k, "nxdomain"):
			blocked += n
		}
	}
	if seen {
		st.Blocked = &blocked
	}
	return st
}
