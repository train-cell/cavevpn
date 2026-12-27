package engine

import (
	"maps"
	"testing"
	"time"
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
	strict := facts{phase: phaseActive, mode: ModeDirect, strict: true, required: all, proofs: good, exitIP: ipNotConfigured}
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

		{"everything proven", strict, StateExit, ""},
		{"through the home gateway", edit(func(f *facts) { f.mode = ModeHome }), StateHome, ""},
		{"exit behind the gateway", edit(func(f *facts) { f.mode = ModeHomeExit }), StateExit, ""},
		{"filters only", facts{phase: phaseActive, mode: ModeFilters, required: []string{CheckDNS}, proofs: map[string]proof{CheckDNS: at(pass, 0)}, exitIP: ipNotConfigured}, StateLocalFilters, ""},

		{"old proof is no proof", edit(func(f *facts) { f.proofs = with(CheckRoute, at(pass, 91*time.Second)) }), StateChecking, ""},
		{"check still running", edit(func(f *facts) { f.proofs = with(CheckDNS, at(pending, 0)) }), StateChecking, ""},
		{"check never made", edit(func(f *facts) { f.proofs = map[string]proof{} }), StateChecking, ""},
		{"after a network change", edit(func(f *facts) { f.proofs = map[string]proof{}; f.reason = ReasonNetwork }), StateChecking, ReasonNetwork},

		{"lost tunnel, blocked", edit(func(f *facts) { f.proofs = with(CheckTunnel, at(failed, 0)) }), StateBlocked, ReasonTunnel},
		{"lost tunnel, manual", edit(func(f *facts) { f.strict = false; f.proofs = with(CheckTunnel, at(failed, 0)) }), StateError, ReasonTunnel},
		{"block not proven", edit(func(f *facts) { f.proofs = with(CheckBlock, at(failed, 0)) }), StateError, ReasonBlock},
		{"own reason of a check", edit(func(f *facts) {
			f.proofs = with(CheckDNS, proof{status: failed, reason: "X", at: now, ttl: time.Minute})
		}), StateBlocked, "X"},
		{"names do not resolve", edit(func(f *facts) { f.proofs = with(CheckDNS, at(failed, 0)) }), StateBlocked, ReasonDNS},
		{"a check the profile does not need", edit(func(f *facts) {
			f.strict, f.required = false, []string{CheckTunnel, CheckRoute}
			f.proofs = with(CheckBlock, at(unsupported, 0))
		}), StateExit, ""},
		{"failure wins over a running check", edit(func(f *facts) {
			f.proofs = with(CheckTunnel, at(pending, 0))
			f.proofs[CheckDNS] = at(failed, 0)
		}), StateBlocked, ReasonDNS},

		{"blocked and proven", facts{phase: phaseBlocked, strict: true, reason: ReasonTunnel, proofs: good}, StateBlocked, ReasonTunnel},
		{"blocked, proof too old", facts{phase: phaseBlocked, strict: true, reason: ReasonTunnel, proofs: map[string]proof{CheckBlock: at(pass, time.Hour)}}, StateError, ReasonTunnel},
		{"never claims a block in manual mode", facts{phase: phaseBlocked, reason: ReasonTunnel, proofs: good}, StateError, ReasonTunnel},
		{"refused", facts{phase: phaseFailed, reason: "PERMISSION_DENIED"}, StateError, "PERMISSION_DENIED"},

		{"address confirmed", edit(func(f *facts) { f.exitIP = ipVerified }), StateExit, ""},
		{"address seen, never confirmed", edit(func(f *facts) { f.exitIP = ipObserved }), StateExit, ""},
		{"service down never cuts traffic", edit(func(f *facts) { f.exitIP = ipUnreachable }), StateDegraded, ReasonVerifier},
		{"address proof expired", edit(func(f *facts) { f.exitIP = ipStale }), StateDegraded, ReasonVerifier},
		{"service down, profile asks for it", edit(func(f *facts) { f.exitIP = ipUnreachable; f.exitIPNeeded = true }), StateBlocked, ReasonVerifier},
		{"went on without it", edit(func(f *facts) { f.exitIP = ipUnreachable; f.exitIPNeeded = true; f.exitIPSkipped = true }), StateDegraded, ReasonUnconfirmed},
		{"wrong address", edit(func(f *facts) { f.exitIP = ipMismatch }), StateBlocked, ReasonMismatch},
		{"wrong address is never skipped", edit(func(f *facts) { f.exitIP = ipMismatch; f.exitIPNeeded = true; f.exitIPSkipped = true }), StateBlocked, ReasonMismatch},
		{"wrong address, manual", edit(func(f *facts) { f.exitIP = ipMismatch; f.strict = false }), StateError, ReasonMismatch},
	} {
		if s, r := derive(tc.f, now); s != tc.state || r != tc.reason {
			t.Errorf("%s: %s %q, want %s %q", tc.name, s, r, tc.state, tc.reason)
		}
	}
}
