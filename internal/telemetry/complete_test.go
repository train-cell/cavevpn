package telemetry

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
)

// tunnel is one that carries data all the time. The engine read its counters
// when it came into use.
type tunnel struct {
	mu            sync.Mutex
	id            string
	born          time.Time
	before        uint64 // what our own checks had needed until then
	names         uint64 // asked before it came into use
	trouble       error
	slow          time.Duration
	lab           *lab
	first         agentapi.Counters
	ended, counts uint64
}

const everySecond = 50_000

func (s *tunnel) open(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.id != "" {
		s.ended += s.bytes() - s.before
	}
	s.id, s.born, s.before, s.names = id, time.Now(), 700, s.names+uint64(len(id))
	s.first = s.now()
}

func (s *tunnel) bytes() uint64 {
	return s.before + uint64(time.Since(s.born).Seconds()*everySecond)
}

func (s *tunnel) now() agentapi.Counters {
	up := true
	return agentapi.Counters{At: s.lab.Mono(), InterfaceUp: &up, SessionID: s.id, RxBytes: ptr(s.bytes()), TxBytes: ptr(s.bytes()),
		DNSQueries: ptr(s.names + s.bytes()/everySecond), DNSBlocked: ptr(s.names + s.bytes()/everySecond)}
}

// ReadCounters is slow or fails while the computer has other things to do.
func (s *tunnel) ReadCounters(context.Context) (agentapi.Counters, error) {
	s.mu.Lock()
	slow, trouble := s.slow, s.trouble
	s.mu.Unlock()
	time.Sleep(slow)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.now(), trouble
}

func (s *tunnel) set(slow time.Duration, trouble error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.slow, s.trouble = slow, trouble
}

// The window shows what the tunnel carried since it came into use. A computer
// that is busy answers late or not at all, and its clock is set right while it
// runs. None of that may make the number smaller for good.
func TestTheTotalIsComplete(t *testing.T) {
	for name, trouble := range map[string]func(l *lab, s *tunnel){
		"nothing happens":                func(*lab, *tunnel) {},
		"one reading fails":              func(_ *lab, s *tunnel) { s.set(0, errors.New("busy")); time.Sleep(6 * time.Second); s.set(0, nil) },
		"readings fail for five minutes": func(_ *lab, s *tunnel) { s.set(0, errors.New("busy")); time.Sleep(5 * time.Minute); s.set(0, nil) },
		"readings come too late":         func(_ *lab, s *tunnel) { s.set(5*time.Second, nil); time.Sleep(time.Minute); s.set(0, nil) },
		"the clock goes forward":         func(l *lab, _ *tunnel) { l.set(func() { l.offset += 3 * time.Second }) },
		"the clock goes back":            func(l *lab, _ *tunnel) { l.set(func() { l.offset -= 3 * time.Second }) },
		"the computer sleeps":            func(l *lab, _ *tunnel) { l.set(func() { l.offset += 2 * time.Hour }) },
	} {
		for how, first := range map[string]time.Duration{"": 0, ", and the first reading is late": 7 * time.Second} {
			for _, hidden := range []bool{false, true} {
				if hidden {
					how += ", no window"
				}
				t.Run(name+how, func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						l := newLab(t)
						l.hidden = hidden
						s := &tunnel{lab: l}
						m := l.start(t, Options{Counters: s, Began: func() (agentapi.Counters, bool) {
							s.mu.Lock()
							defer s.mu.Unlock()
							return s.first, s.id != ""
						}})
						defer m.Stop()
						s.set(first, nil)
						l.enter(m, state("CONNECTING", "DIRECT"))
						time.Sleep(300 * time.Millisecond)
						s.open("a")
						l.enter(m, state("EXIT_ACTIVE", "DIRECT"))
						time.Sleep(first)
						s.set(0, nil)
						time.Sleep(40 * time.Second)
						trouble(l, s)
						time.Sleep(40 * time.Second)

						check := func() {
							t.Helper()
							window(t, m, "session") // whoever looks gets a new reading
							synctest.Wait()
							s.mu.Lock()
							want := float64(s.ended + s.bytes() - s.before)
							s.mu.Unlock()
							sum := window(t, m, "session")
							for _, way := range []string{"rx", "tx"} {
								got, _ := total(find(t, sum, "vpn_transfer_bytes_total", map[string]any{"direction": way, "leg": "exit"}))
								if got < want*0.999 || got > want*1.001 {
									t.Errorf("%s: %.0f shown, %.0f carried", way, got, want)
								}
							}
							ticks := l.sent()
							if hidden {
								return
							}
							if last := ticks[len(ticks)-1]; last.RxBytes == nil || float64(*last.RxBytes) < want*0.999 || float64(*last.RxBytes) > want*1.001 {
								t.Errorf("the window was told %v of %.0f", *last.RxBytes, want)
							}
						}
						check()

						// Another exit, and again it takes a while until anybody can read.
						next := state("EXIT_ACTIVE", "DIRECT")
						next.ActiveExitID = ptr("other")
						s.set(first, nil)
						s.open("b")
						l.enter(m, next)
						time.Sleep(first)
						s.set(0, nil)
						time.Sleep(40 * time.Second)
						check()
					})
				})
			}
		}
	}
}
