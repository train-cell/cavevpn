package engine

import (
	"encoding/json"
	"maps"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/storage"
)

func TestDeriveState(t *testing.T) {
	const now = 1000 * time.Second
	at := func(status string, age time.Duration) proof {
		return proof{status: status, at: now - age, ttl: 90 * time.Second}
	}
	all := []string{CheckTunnel, CheckRoute, CheckBlock, CheckDNS, CheckV4, CheckV6}
	good := map[string]proof{}
	for _, c := range all {
		good[c] = at(pass, time.Second)
	}
	with := func(c string, p proof) map[string]proof {
		m := maps.Clone(good)
		m[c] = p
		return m
	}
	// The same look at a guard that lets no application out.
	held := func(age time.Duration) proof { p := at(pass, age); p.shut = true; return p }
	shut := with(CheckBlock, held(time.Second))
	strict := facts{phase: phaseActive, mode: ModeDirect, required: all, proofs: good, exitIP: ipNotConfigured}
	edit := func(f func(*facts)) facts { x := strict; f(&x); return x }

	for _, tc := range []struct {
		name          string
		f             facts
		state, reason string
	}{
		{"nothing asked", facts{}, StateOff, ""},
		{"after a start", facts{phase: phaseRecovering}, StateRecovering, ""},
		{"connecting shows why it takes long", facts{phase: phaseConnecting, reason: ReasonTunnel}, StateConnecting, ReasonTunnel},
		{"tunnel up, nothing proven", facts{phase: phaseChecking}, StateChecking, ""},
		{"disconnecting", facts{phase: phaseDisconnecting}, StateDisconnecting, ""},
		{"paused", facts{phase: phasePaused}, StatePaused, ""},
		{"off again after a failure", facts{phase: phaseIdle, reason: "NO_HANDSHAKE"}, StateOff, "NO_HANDSHAKE"},

		{"everything proven", strict, StateExit, ""},
		{"through the home gateway", edit(func(f *facts) { f.mode = ModeHome }), StateHome, ""},
		{"exit behind the gateway", edit(func(f *facts) { f.mode = ModeHomeExit }), StateExit, ""},
		{"filters only", facts{phase: phaseActive, mode: ModeFilters, required: []string{CheckDNS}, proofs: map[string]proof{CheckDNS: at(pass, 0)}, exitIP: ipNotConfigured}, StateLocalFilters, ""},

		{"old proof is no proof", edit(func(f *facts) { f.proofs = with(CheckRoute, at(pass, 91*time.Second)) }), StateChecking, ""},
		{"check still running", edit(func(f *facts) { f.proofs = with(CheckDNS, at(pending, 0)) }), StateChecking, ""},
		{"check never made", edit(func(f *facts) { f.proofs = map[string]proof{} }), StateChecking, ""},
		{"after a network change", edit(func(f *facts) { f.proofs = map[string]proof{}; f.reason = ReasonNetwork }), StateChecking, ReasonNetwork},

		{"lost tunnel, only the way beside it is closed", edit(func(f *facts) { f.proofs = with(CheckTunnel, at(failed, 0)) }), StateDegraded, ReasonTunnel},
		{"block not proven", edit(func(f *facts) { f.proofs = with(CheckBlock, at(failed, 0)) }), StateError, ReasonBlock},
		{"own reason of a check", edit(func(f *facts) {
			f.proofs = with(CheckDNS, proof{status: failed, reason: "X", at: now, ttl: time.Minute})
		}), StateDegraded, "X"},
		{"names do not resolve", edit(func(f *facts) { f.proofs = with(CheckDNS, at(failed, 0)) }), StateDegraded, ReasonDNS},
		{"names do not resolve, and nobody knows about the guard", edit(func(f *facts) {
			f.proofs = with(CheckDNS, at(failed, 0))
			f.proofs[CheckBlock] = at(unknown, 0)
		}), StateError, ReasonDNS},
		{"a check the profile does not need", edit(func(f *facts) {
			f.required = []string{CheckTunnel, CheckRoute}
			f.proofs = with(CheckBlock, at(unsupported, 0))
		}), StateExit, ""},
		{"the guard of a manual profile does not hold", edit(func(f *facts) {
			f.required = []string{CheckTunnel, CheckRoute}
			f.proofs = with(CheckBlock, at(failed, 0))
		}), StateError, ReasonBlock},
		{"nobody can tell about the guard of a manual profile", edit(func(f *facts) {
			f.required = []string{CheckTunnel, CheckRoute}
			f.proofs = with(CheckBlock, at(unknown, 0))
		}), StateDegraded, ReasonBlock},
		{"nor about the address, which has to be right", edit(func(f *facts) {
			f.required = []string{CheckTunnel, CheckRoute}
			f.proofs = with(CheckBlock, at(unknown, 0))
			f.exitIPNeeded = true
		}), StateError, ReasonVerifier},
		{"without a network there is nothing to try that guard with", edit(func(f *facts) {
			f.required = []string{CheckTunnel, CheckRoute}
			f.proofs = with(CheckBlock, proof{status: unknown, detail: ReasonUnseen, at: now, ttl: time.Minute})
		}), StateChecking, ReasonOffline},
		{"what nobody could tell long ago is no alarm", edit(func(f *facts) {
			f.required = []string{CheckTunnel, CheckRoute}
			f.proofs = with(CheckBlock, at(unknown, 91*time.Second))
		}), StateExit, ""},
		{"this network tries to pull traffic out", edit(func(f *facts) {
			f.required = []string{CheckTunnel}
			f.proofs = with(CheckRoute, proof{status: unknown, reason: ReasonBypass, at: now, ttl: time.Minute})
		}), StateDegraded, ReasonBypass},
		{"failure wins over a running check", edit(func(f *facts) {
			f.proofs = with(CheckTunnel, at(pending, 0))
			f.proofs[CheckDNS] = at(failed, 0)
		}), StateDegraded, ReasonDNS},

		{"family the exit does not carry", edit(func(f *facts) { f.proofs = with(CheckV6, at(unsupported, 0)) }), StateExit, ""},
		{"nobody could check the block", edit(func(f *facts) { f.proofs = with(CheckBlock, at(unsupported, 0)) }), StateChecking, ""},
		{"filters stopped working", facts{phase: phaseActive, mode: ModeFilters, required: []string{CheckDNS}, proofs: map[string]proof{CheckDNS: at(failed, 0), CheckBlock: at(pass, 0)}}, StateError, ReasonDNS},

		{"blocked and proven", facts{phase: phaseBlocked, reason: ReasonTunnel, proofs: shut}, StateBlocked, ReasonTunnel},
		{"not blocked while the tunnel is open", facts{phase: phaseBlocked, reason: ReasonTunnel, proofs: good}, StateDegraded, ReasonTunnel},
		{"blocked, proof too old", facts{phase: phaseBlocked, reason: ReasonTunnel, proofs: map[string]proof{CheckBlock: held(time.Hour)}}, StateError, ReasonTunnel},
		{"blocked, but nobody can tell without a network", facts{phase: phaseBlocked, reason: ReasonOffline, proofs: map[string]proof{CheckBlock: at(unknown, 0)}}, StateError, ReasonOffline},
		{"just started, no network to try the guard with", facts{phase: phaseBlocked, reason: ReasonOffline, looking: now + time.Second, proofs: map[string]proof{CheckBlock: at(unknown, 0)}}, StateRecovering, ReasonOffline},
		{"just started, nobody has looked", facts{phase: phaseBlocked, reason: ReasonOffline, looking: now + time.Second}, StateRecovering, ReasonOffline},
		{"just started, the guard holds", facts{phase: phaseBlocked, reason: ReasonOffline, looking: now + time.Second, proofs: shut}, StateBlocked, ReasonOffline},
		{"just started, the guard is gone", facts{phase: phaseBlocked, reason: ReasonOffline, looking: now + time.Second, proofs: map[string]proof{CheckBlock: at(failed, 0)}}, StateError, ReasonOffline},
		{"started a while ago, still nobody can tell", facts{phase: phaseBlocked, reason: ReasonOffline, looking: now, proofs: map[string]proof{CheckBlock: at(unknown, 0)}}, StateError, ReasonOffline},
		{"refused", facts{phase: phaseFailed, reason: "PERMISSION_DENIED"}, StateError, "PERMISSION_DENIED"},

		{"address confirmed", edit(func(f *facts) { f.exitIP = ipVerified }), StateExit, ""},
		{"address seen, never confirmed", edit(func(f *facts) { f.exitIP = ipObserved }), StateExit, ""},
		{"service down never cuts traffic", edit(func(f *facts) { f.exitIP = ipUnreachable }), StateDegraded, ReasonVerifier},
		{"address proof expired", edit(func(f *facts) { f.exitIP = ipStale }), StateDegraded, ReasonVerifier},
		{"service down, profile asks for it, held", facts{phase: phaseBlocked, reason: ReasonVerifier, proofs: shut, exitIP: ipUnreachable, exitIPNeeded: true}, StateBlocked, ReasonVerifier},
		{"service down, profile asks for it, not held yet", edit(func(f *facts) { f.exitIP = ipUnreachable; f.exitIPNeeded = true }), StateError, ReasonVerifier},
		{"went on without it", edit(func(f *facts) { f.exitIP = ipUnreachable; f.exitIPNeeded = true; f.exitIPSkipped = true }), StateDegraded, ReasonUnconfirmed},
		{"wrong address, held", facts{phase: phaseBlocked, reason: ReasonMismatch, proofs: shut, exitIP: ipMismatch}, StateBlocked, ReasonMismatch},
		{"wrong address, traffic flows", edit(func(f *facts) { f.exitIP = ipMismatch }), StateError, ReasonMismatch},
		{"wrong address is never skipped", edit(func(f *facts) { f.exitIP = ipMismatch; f.exitIPNeeded = true; f.exitIPSkipped = true }), StateError, ReasonMismatch},
	} {
		if s, r := derive(tc.f, now); s != tc.state || r != tc.reason {
			t.Errorf("%s: %s %q, want %s %q", tc.name, s, r, tc.state, tc.reason)
		}
	}
}

// An exception of an hour is over after an hour, whatever happens to the clock.
func TestLeaseLeft(t *testing.T) {
	made := time.Date(2027, 3, 28, 0, 30, 0, 0, time.UTC)
	athens := time.FixedZone("summer time", 3*60*60)
	l := storage.Lease{ID: "one", CreatedAt: made, ExpiresAt: made.Add(time.Hour), Boot: "this start", Mono: 5 * time.Hour}
	for name, c := range map[string]struct {
		clock, ran time.Duration // since the exception was made
		boot       string
		want       time.Duration
	}{
		"nothing special":                       {40 * time.Minute, 40 * time.Minute, "this start", 20 * time.Minute},
		"the clock is set back":                 {10 * time.Minute, 40 * time.Minute, "this start", 20 * time.Minute},
		"the clock is set back and it is over":  {10 * time.Minute, 61 * time.Minute, "this start", 0},
		"the clock is set before the exception": {-2 * time.Hour, 40 * time.Minute, "this start", 0},
		"the clock is set forward":              {2 * time.Hour, 10 * time.Minute, "this start", 0},
		"after a restart":                       {40 * time.Minute, -5 * time.Hour, "next start", 20 * time.Minute},
		"after a restart with an older clock":   {-24 * time.Hour, -5 * time.Hour, "next start", 0},
		"a restart and a clock a little older":  {5 * time.Minute, -5 * time.Hour, "next start", 25 * time.Minute},
	} {
		for _, zone := range []*time.Location{time.UTC, athens} {
			// When it was last noted, 35 of the 60 minutes were used up.
			st := storage.AgentState{Leases: []storage.Lease{l}, Settings: map[string]json.RawMessage{spentKey: json.RawMessage(`{"one":2100000000000}`)}}
			now, mono := made.Add(c.clock).In(zone), l.Mono+c.ran
			var m model
			m.load(st, mono, now, c.boot)
			if got := leaseLeft(m.leases["one"], now, mono); got != c.want {
				t.Errorf("%s: %v left instead of %v", name, got, c.want)
			}
		}
	}
}
