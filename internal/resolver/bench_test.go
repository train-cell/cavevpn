//go:build linux

package resolver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	mrand "math/rand"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/train-cell/cavevpn/internal/dns"
)

// TestCompareFilterDesigns measures filtering in Unbound (A) against filtering
// in the relay (B). Both start from the file a download left on the disk, a zone
// file for A and an index file for B, and the clock stops at the first correct
// answer to a blocked and to an allowed name. What it takes to make those files
// from a downloaded list is measured on its own, because it happens once per
// download and not at every start.
//
// The pause is the longest time without an answer. Questions go out about every
// millisecond at best, so nothing below roughly 5 ms can be told apart.
//
// It takes a minute, so it only runs when asked for:
//
//	CAVEVPN_BENCH=1 tools/lab-engine/run.sh go test -v -timeout 20m -run CompareFilterDesigns ./internal/resolver
func TestCompareFilterDesigns(t *testing.T) {
	if os.Getenv("CAVEVPN_BENCH") == "" {
		t.Skip("set CAVEVPN_BENCH=1")
	}
	p := startProvider(t, "dns.provider.test")
	t.Logf("%-22s %9s %9s %9s %9s %9s %9s %9s %9s", "design", "rules", "make file", "start", "memory", "pause", "p50", "p99", "per s")
	for _, n := range []int{0, 100_000, 300_000, 1_000_000} {
		list := &bytes.Buffer{}
		r := mrand.New(mrand.NewSource(1))
		for i := 0; i < n; i++ {
			fmt.Fprintf(list, "ads%d.site%d.lab\n", i, r.Intn(n/3+1))
		}
		row := func(design string, file, start time.Duration, mem int64, pause time.Duration, at netip.AddrPort) {
			p50, p99 := latency(t, at)
			t.Logf("%-22s %9d %9s %9s %8dM %9s %9s %9s %9d", design, n, file.Round(time.Millisecond), start.Round(time.Millisecond), mem>>20,
				pause.Round(100*time.Microsecond), p50.Round(time.Microsecond), p99.Round(time.Microsecond), rate(t, at))
		}
		build := func() *dns.Index {
			var b dns.Builder
			if n > 0 {
				if _, err := dns.Parse(bytes.NewReader(list.Bytes()), dns.ParseOptions{Below: true}, &b); err != nil {
					t.Fatal(err)
				}
			}
			return b.Build()
		}
		save := func(path string, write func(*os.File) error) {
			f, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := errors.Join(write(f), f.Sync(), f.Close()); err != nil {
				t.Fatal(err)
			}
		}
		dir, blocked := t.TempDir(), ""
		if n > 0 {
			blocked, _ = build().Rule(n / 2)
		}

		// A: the zones are part of the resolver.
		zone := filepath.Join(dir, "ads.zone")
		begin := time.Now()
		save(zone, func(f *os.File) error { return dns.WriteZone(f, build(), 1) })
		file := time.Since(begin)
		begin = time.Now()
		at, pid, reload, stop := zoneBench(t, p, zone, n)
		correct(t, at, blocked)
		start := time.Since(begin)
		pause := longestPause(t, at, reload)
		row("A zones in Unbound", file, start, resident(t, pid), pause, at)
		stop()

		// B: the relay holds the index.
		index := filepath.Join(dir, "ads.idx")
		begin = time.Now()
		save(index, func(f *os.File) error { _, err := build().WriteTo(f); return err })
		file = time.Since(begin)
		s := service(t, p, nil)
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		begin = time.Now()
		raw, err := os.ReadFile(index)
		if err != nil {
			t.Fatal(err)
		}
		x, err := dns.OpenIndex(raw) // checks every byte
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(s.SetRules(ctx, map[string]*dns.Index{dns.Ads: x}, nil), s.Start(ctx, p.Provider, false)); err != nil {
			t.Fatal(err)
		}
		correct(t, s.Addrs()[0], blocked)
		start = time.Since(begin)
		var b2 dns.Builder
		x.Each(nil, func(name string, below bool) { b2.Add(name, below) })
		b2.Add("one.more.lab", true)
		y := b2.Build()
		pause = longestPause(t, s.Addrs()[0], func() {
			if err := s.SetRules(ctx, map[string]*dns.Index{dns.Ads: y}, nil); err != nil {
				t.Fatal(err)
			}
		})
		mem := resident(t, s.proc.PID()) + resident(t, s.back.cmd.Process.Pid)
		row("B relay before Unbound", file, start, mem, pause, s.Addrs()[0])
		s.Stop()
		cancel()
	}
}

// correct returns once both kinds of names get the right answer.
func correct(t *testing.T, at netip.AddrPort, blocked string) {
	t.Helper()
	for name, want := range map[string]dnsmessage.RCode{"www.site.lab": dnsmessage.RCodeSuccess, blocked: dnsmessage.RCodeNameError} {
		if name == "" {
			continue
		}
		for end := time.Now().Add(20 * time.Second); ; time.Sleep(time.Millisecond) {
			if r, err := dns.Exchange(short(t, time.Second), "udp", at, name, dnsmessage.TypeA); err == nil && r.RCode == want {
				break
			}
			if time.Now().After(end) {
				t.Fatalf("%s never got the right answer", name)
			}
		}
	}
}

func zoneBench(t *testing.T, p *provider, zone string, rules int) (at netip.AddrPort, pid int, reload func(), stop func()) {
	t.Helper()
	dir := t.TempDir()
	at, err := freePort()
	if err != nil {
		t.Fatal(err)
	}
	c := Config{Dir: dir, Listen: []netip.AddrPort{at}, Provider: p.Provider, CABundle: p.ca}
	if rules > 0 {
		c.Zones = []Zone{{Name: "ads.rpz.cavevpn", File: zone}}
	}
	text, err := c.render([]string{p.anchor})
	if err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(dir, "unbound.conf")
	if err := os.WriteFile(conf, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("unbound", "-d", "-c", conf)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ready := func() bool {
		r, err := dns.Exchange(short(t, 50*time.Millisecond), "udp", at, dns.CheckAllowed, 1)
		return err == nil && r.RCode == 0
	}
	for !ready() {
		time.Sleep(5 * time.Millisecond)
	}
	return at, cmd.Process.Pid, func() {
		_ = cmd.Process.Signal(syscall.SIGHUP)
		time.Sleep(20 * time.Millisecond)
		for !ready() {
			time.Sleep(5 * time.Millisecond)
		}
	}, func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }
}

// longestPause is the longest time without an answer while fn runs.
func longestPause(t *testing.T, at netip.AddrPort, fn func()) time.Duration {
	c, err := net.Dial("udp", at.String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	q := rawQuestion(dns.CheckAllowed)
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(200 * time.Microsecond):
				_, _ = c.Write(q)
			}
		}
	}()
	var longest atomic.Int64
	done := make(chan struct{})
	go func() {
		defer close(done)
		b, last := make([]byte, 1500), time.Now()
		for {
			_ = c.SetReadDeadline(time.Now().Add(time.Second))
			_, err := c.Read(b)
			if err == nil {
				longest.Store(max(longest.Load(), int64(time.Since(last))))
				last = time.Now()
				continue
			}
			select {
			case <-stop:
				return
			default:
			}
		}
	}()
	time.Sleep(100 * time.Millisecond)
	longest.Store(0)
	fn()
	time.Sleep(300 * time.Millisecond)
	close(stop)
	<-done
	return time.Duration(longest.Load())
}

func rawQuestion(name string) []byte {
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: 1, RecursionDesired: true})
	_ = b.StartQuestions()
	_ = b.Question(dnsmessage.Question{Name: dnsmessage.MustNewName(name + "."), Type: 1, Class: 1})
	q, _ := b.Finish()
	return q
}

// latency asks for names the cache has, one after the other, so it measures the
// way through this computer and not the network.
func latency(t *testing.T, at netip.AddrPort) (p50, p99 time.Duration) {
	c, err := net.Dial("udp", at.String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	q, b := rawQuestion("www.site.lab"), make([]byte, 1500)
	var d []time.Duration
	for i := 0; i < 20_500; i++ {
		start := time.Now()
		_ = c.SetReadDeadline(start.Add(2 * time.Second))
		_, _ = c.Write(q)
		if _, err := c.Read(b); err != nil {
			t.Fatalf("question %d got no answer", i)
		}
		if i >= 500 {
			d = append(d, time.Since(start))
		}
	}
	slices.Sort(d)
	return d[len(d)/2], d[len(d)*99/100]
}

// rate counts answers per second with 32 programs asking at once.
func rate(t *testing.T, at netip.AddrPort) int {
	var n, lost atomic.Int64
	var wg sync.WaitGroup
	const length = 3 * time.Second
	end := time.Now().Add(length)
	for range 32 {
		wg.Go(func() {
			c, err := net.Dial("udp", at.String())
			if err != nil {
				return
			}
			defer c.Close()
			q, b := rawQuestion("www.site.lab"), make([]byte, 1500)
			for time.Now().Before(end) {
				_ = c.SetReadDeadline(time.Now().Add(time.Second))
				_, _ = c.Write(q)
				if _, err := c.Read(b); err != nil {
					lost.Add(1)
				} else {
					n.Add(1)
				}
			}
		})
	}
	wg.Wait()
	if lost.Load() > 0 {
		t.Logf("%d questions got no answer under load", lost.Load())
	}
	return int(float64(n.Load()) / length.Seconds())
}

func resident(t *testing.T, pid int) int64 {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "VmRSS:"); ok {
			kb, _ := strconv.ParseInt(strings.Fields(v)[0], 10, 64)
			return kb << 10
		}
	}
	return 0
}
