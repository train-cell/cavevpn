//go:build linux

package nethelper

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/google/nftables"
	"github.com/google/nftables/binaryutil"
	"github.com/vishvananda/netlink"

	"github.com/train-cell/cavevpn/internal/crash"
	"github.com/train-cell/cavevpn/internal/netstate"
)

const (
	nftProgram  = "/usr/sbin/nft"
	ctlProgram  = "/usr/bin/systemctl"
	programTime = 30 * time.Second
)

// run starts one of the few fixed programs, without a shell and without any
// environment of the caller. Input goes through stdin, never through argv.
func (l *Linux) run(ctx context.Context, input string, program string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, programTime)
	defer cancel()
	c := exec.CommandContext(ctx, program, args...)
	c.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
	c.Stdin = strings.NewReader(input)
	var out, errs bytes.Buffer
	c.Stdout, c.Stderr = &out, &errs
	if err := c.Start(); err != nil {
		return nil, err
	}
	pid := c.Process.Pid
	l.mu.Lock()
	l.children[pid] = true
	l.mu.Unlock()
	time.AfterFunc(time.Minute, func() { l.mu.Lock(); delete(l.children, pid); l.mu.Unlock() })
	if err := c.Wait(); err != nil {
		line, _, _ := strings.Cut(strings.TrimSpace(errs.String()), "\n")
		return nil, fmt.Errorf("%s: %w: %s", program, err, line)
	}
	return out.Bytes(), nil
}

func (l *Linux) nft(ctx context.Context, rules string) error {
	_, err := l.run(ctx, rules, nftProgram, "-f", "-")
	return err
}

// Check lets nft and unbound read everything without applying it.
func (l *Linux) Check(ctx context.Context, v netstate.View) error {
	if _, err := l.run(ctx, v.Main(), nftProgram, "--check", "-f", "-"); err != nil {
		return err
	}
	if err := l.missingZones(); err != nil {
		return err
	}
	for _, p := range v.Policy.InUse() {
		if p.Mode == netstate.ModeExit {
			if _, err := l.run(ctx, v.Namespace(v.Exits[p.ExitID]), nftProgram, "--check", "-f", "-"); err != nil {
				return err
			}
		}
		if err := l.checkResolver(ctx, v, p); err != nil {
			return err
		}
	}
	return nil
}

// Rules loads the machine's ruleset in one transaction and remembers how the
// kernel shows it, to notice edits by others.
func (l *Linux) Rules(ctx context.Context, v netstate.View) error {
	l.keepCounters()
	if err := l.nft(ctx, v.Main()); err != nil {
		return err
	}
	text, err := l.list(ctx)
	if err != nil {
		return err
	}
	l.mu.Lock()
	l.listing = text
	l.mu.Unlock()
	return nil
}

var movingParts = regexp.MustCompile(`(?s)(map peer4|map peer6|set closed|set paused) \{.*?\n\t\}`)

// list returns the ruleset without counters and without the parts that change
// for single devices, reduced to a hash.
func (l *Linux) list(ctx context.Context) (string, error) {
	out, err := l.run(ctx, "", nftProgram, "-nn", "-s", "list", "table", "inet", netstate.Table)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(movingParts.ReplaceAll(out, nil))
	return hex.EncodeToString(sum[:]), nil
}

// Intact compares the kernel with what was loaded last.
func (l *Linux) Intact(ctx context.Context, v netstate.View) (bool, error) {
	text, err := l.list(ctx)
	if err != nil {
		return false, nil // the table is gone
	}
	l.mu.Lock()
	same := text == l.listing
	l.mu.Unlock()
	if !same {
		return false, nil
	}
	c, table, err := l.table()
	if err != nil {
		return false, err
	}
	for name, want := range l.elements(v) {
		have, err := read(c, table, name)
		if err != nil {
			return false, nil
		}
		if len(have) != len(want) {
			return false, nil
		}
		for k, val := range want {
			if have[k] != val {
				return false, nil
			}
		}
	}
	return true, nil
}

// elements are the parts of the rules that change without a reload.
func (l *Linux) elements(v netstate.View) map[string]map[string]string {
	out := map[string]map[string]string{"peer4": {}, "peer6": {}, "closed": {}, "paused": {}}
	for _, p := range v.Peers {
		if mark, ok := v.PeerMark(p); ok {
			val := string(binaryutil.NativeEndian.PutUint32(mark))
			out["peer4"][string(p.Address4.AsSlice())] = val
			out["peer6"][string(p.Address6.AsSlice())] = val
		}
	}
	for name, slots := range map[string][]int{"closed": v.Closed, "paused": v.Paused} {
		for _, s := range slots {
			out[name][string(binaryutil.NativeEndian.PutUint32(netstate.Mark(s)))] = ""
		}
	}
	return out
}

func (l *Linux) table() (*nftables.Conn, *nftables.Table, error) {
	c, err := nftables.New()
	if err != nil {
		return nil, nil, err
	}
	return c, &nftables.Table{Name: netstate.Table, Family: nftables.TableFamilyINet}, nil
}

func read(c *nftables.Conn, t *nftables.Table, name string) (map[string]string, error) {
	set, err := c.GetSetByName(t, name)
	if err != nil {
		return nil, err
	}
	list, err := c.GetSetElements(set)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(list))
	for _, e := range list {
		out[string(e.Key)] = string(e.Val)
	}
	return out, nil
}

// mapDevice changes the profile of one device. Two small messages to the
// kernel, no reload and no new process.
func (l *Linux) mapDevice(p netstate.Peer, mark uint32, on bool) error {
	c, t, err := l.table()
	if err != nil {
		return err
	}
	val := binaryutil.NativeEndian.PutUint32(mark)
	for _, m := range []struct {
		name string
		addr netip.Addr
	}{{"peer4", p.Address4}, {"peer6", p.Address6}} {
		set, err := c.GetSetByName(t, m.name)
		if err != nil {
			return fmt.Errorf("device map: %w", err)
		}
		have, err := read(c, t, m.name)
		if err != nil {
			return err
		}
		key := m.addr.AsSlice()
		old, exists := have[string(key)]
		if exists && on && old == string(val) || !exists && !on {
			continue
		}
		if exists {
			if err := c.SetDeleteElements(set, []nftables.SetElement{{Key: key, Val: []byte(old)}}); err != nil {
				return err
			}
		}
		if on {
			if err := c.SetAddElements(set, []nftables.SetElement{{Key: key, Val: val}}); err != nil {
				return err
			}
		}
	}
	return c.Flush()
}

// SetClosed changes which profiles pass nothing, and ends the pause of all of
// them in the same step.
func (l *Linux) SetClosed(_ context.Context, slots []int) error {
	c, t, err := l.table()
	if err != nil {
		return err
	}
	set, err := c.GetSetByName(t, "closed")
	if err != nil {
		return err
	}
	have, err := read(c, t, "closed")
	if err != nil {
		return err
	}
	var add, del []nftables.SetElement
	want := map[string]bool{}
	for _, s := range slots {
		k := binaryutil.NativeEndian.PutUint32(netstate.Mark(s))
		want[string(k)] = true
		if _, ok := have[string(k)]; !ok {
			add = append(add, nftables.SetElement{Key: k})
		}
	}
	for k := range have {
		if !want[k] {
			del = append(del, nftables.SetElement{Key: []byte(k)})
		}
	}
	paused, err := c.GetSetByName(t, "paused")
	if err == nil {
		c.FlushSet(paused)
	} else if !errors.Is(err, syscall.ENOENT) { // the rules of an earlier version have none
		return err
	}
	if len(add) > 0 {
		if err := c.SetAddElements(set, add); err != nil {
			return err
		}
	}
	if len(del) > 0 {
		if err := c.SetDeleteElements(set, del); err != nil {
			return err
		}
	}
	return c.Flush()
}

func (l *Linux) dropTable() error {
	c, t, err := l.table()
	if err != nil {
		return err
	}
	tables, err := c.ListTablesOfFamily(nftables.TableFamilyINet)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(tables, func(x *nftables.Table) bool { return x.Name == t.Name }) {
		return nil
	}
	c.DelTable(t)
	return c.Flush()
}

// counters reads refused packets since the last reload.
func (l *Linux) counters() map[string]uint64 {
	out := map[string]uint64{}
	c, t, err := l.table()
	if err != nil {
		return out
	}
	objects, err := c.GetObjects(t)
	if err != nil {
		return out
	}
	for _, o := range objects {
		if n, ok := o.(*nftables.CounterObj); ok {
			out[n.Name] = n.Packets
		}
	}
	return out
}

// keepCounters carries the counts over a reload, which starts them at zero.
func (l *Linux) keepCounters() {
	now := l.counters()
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, n := range now {
		l.dropped[k] += n
	}
}

// Changes waits for the kernel to report something. It costs nothing while
// nothing happens.
func (l *Linux) Changes(ctx context.Context) (<-chan string, error) {
	out := make(chan string, 2)
	tell := func(kind string) {
		select {
		case out <- kind:
		default:
		}
	}
	addrs := make(chan netlink.AddrUpdate, 32)
	if err := netlink.AddrSubscribe(addrs, ctx.Done()); err != nil {
		return nil, err
	}
	go func() {
		defer crash.Report()
		for u := range addrs {
			if link, err := netlink.LinkByIndex(u.LinkIndex); err == nil && !strings.HasPrefix(link.Attrs().Name, "cavevpn") {
				tell("network")
			}
		}
	}()

	c, err := nftables.New(nftables.AsLasting())
	if err != nil {
		return out, err
	}
	mon := nftables.NewMonitor(nftables.WithMonitorEventBuffer(256))
	events, err := c.AddGenerationalMonitor(mon)
	if err != nil {
		return out, errors.Join(err, c.CloseLasting())
	}
	go func() {
		<-ctx.Done()
		_ = mon.Close()
	}()
	own := uint32(os.Getpid())
	go func() {
		defer func() { _ = c.CloseLasting() }()
		defer crash.Report()
		var settle <-chan time.Time
		for {
			select {
			case ev, ok := <-events:
				if !ok {
					if ctx.Err() == nil {
						tell("rules") // the listener broke, so look once more
					}
					return
				}
				gen, known := ev.GeneratedBy.Data.(*nftables.GenMsg)
				if known {
					l.mu.Lock()
					mine := gen.ProcPID == own || l.children[int(gen.ProcPID)]
					l.mu.Unlock()
					if mine {
						continue
					}
				}
				settle = time.After(200 * time.Millisecond)
			case <-settle:
				settle = nil
				tell("rules")
			}
		}
	}()
	return out, nil
}
