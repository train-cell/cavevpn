package engine

import (
	"slices"
	"time"
)

// States a person can see.
const (
	StateOff           = "OFF"
	StateLocalFilters  = "LOCAL_FILTERS"
	StatePaused        = "PAUSED"
	StateRecovering    = "RECOVERING"
	StateDisconnecting = "DISCONNECTING"
	StateConnecting    = "CONNECTING"
	StateChecking      = "CHECKING"
	StateHome          = "HOME_ACTIVE"
	StateExit          = "EXIT_ACTIVE"
	StateDegraded      = "DEGRADED"
	StateBlocked       = "BLOCKED"
	StateError         = "ERROR"
)

// What a person can ask for.
const (
	ModeOff      = "OFF"
	ModeFilters  = "LOCAL_FILTERS"
	ModeDirect   = "DIRECT"
	ModeHome     = "HOME_GATEWAY"
	ModeHomeExit = "GATEWAY_EXIT"

	profileFilters = "LOCAL_FILTER" // how a profile spells ModeFilters
)

// Checks behind the state.
const (
	CheckTunnel = "tunnel"
	CheckRoute  = "route"
	CheckBlock  = "block"
	CheckDNS    = "dns"
	CheckV4     = "egressV4"
	CheckV6     = "egressV6"
	CheckExitIP = "exitIp"
)

// checkOrder is the order in which failures are reported.
var checkOrder = []string{CheckTunnel, CheckRoute, CheckBlock, CheckDNS, CheckV4, CheckV6}

const (
	pass        = "pass"
	failed      = "fail"
	pending     = "pending"
	unknown     = "unknown"
	unsupported = "unsupported"
)

// Status of the public address.
const (
	ipNotConfigured = "not-configured"
	ipPending       = "pending"
	ipVerified      = "verified"
	ipObserved      = "observed"
	ipStale         = "stale"
	ipMismatch      = "mismatch"
	ipUnreachable   = "unreachable"
)

// Reason codes of a snapshot that are not error codes as well. docs/ipc.md
// lists all of them.
const (
	ReasonTunnel      = "TUNNEL_LOST"
	ReasonRoute       = "ROUTE_LOST"
	ReasonBlock       = "BLOCK_NOT_CONFIRMED"
	ReasonDNS         = "DNS_UNAVAILABLE"
	ReasonEgress      = "EGRESS_FAILED"
	ReasonMismatch    = "EXIT_MISMATCH"
	ReasonVerifier    = "VERIFIER_UNREACHABLE"
	ReasonUnconfirmed = "EXIT_IP_UNCONFIRMED"
	ReasonNetwork     = "NETWORK_CHANGED"
	ReasonPortal      = "CAPTIVE_PORTAL"
	ReasonExitGone    = "EXIT_REMOVED"
	ReasonManaged     = "POLICY_MANAGED"
	ReasonConflict    = "RESTORE_CONFLICT"
	ReasonJournal     = "RECOVERY_RECORD_DAMAGED"
	ReasonNoRecord    = "RECOVERY_RECORD_MISSING"
	ReasonDatabase    = "DATABASE_DAMAGED"
	ReasonDatabaseOld = "DATABASE_NOT_UPDATED"
	ReasonInterrupted = "INTERRUPTED"
	ReasonOffline     = "NO_NETWORK"
	ReasonBypass      = "BYPASS_ROUTE"
	ReasonPermission  = "PERMISSION_PENDING"
	ReasonPath        = "GATEWAY_PATH_CHECK"
	ReasonSilent      = "TUNNEL_SILENT"
	ReasonTampered    = "GUARD_TAMPERED"
	ReasonUnseen      = "FLOW_NOT_OBSERVED" // of the guard: without a network there is nothing to try it with

	// Of combined protection. The home gateway may not say which filters it uses.
	ReasonFilters        = "FILTERS_INCOMPLETE"
	ReasonFiltersUnknown = "FILTERS_NOT_KNOWN"
)

var checkReason = map[string]string{CheckTunnel: ReasonTunnel, CheckRoute: ReasonRoute, CheckBlock: ReasonBlock, CheckDNS: ReasonDNS, CheckV4: ReasonEgress, CheckV6: ReasonEgress}

// phase is what the coordinator is doing. Which state it leads to depends on
// the evidence.
type phase int

const (
	phaseIdle phase = iota
	phaseRecovering
	phaseConnecting // before the tunnel is up
	phaseChecking   // the tunnel is up and not proven yet
	phaseActive
	phasePaused
	phaseDisconnecting
	phaseBlocked // traffic must stay blocked and nothing works at the moment
	phaseFailed
)

// proof is one check with an end date.
type proof struct {
	status string
	reason string // instead of the usual reason of the check, when it says more
	shut   bool   // of the guard: it lets no application out, not even into the tunnel
	detail string // what exactly was found, shown next to the check
	wall   time.Time
	at     time.Duration // running time, which also counts standby
	ttl    time.Duration
}

// unseen says that the guard is in place, and that there is no network to try it
// with. Nothing can leave then either.
func (p proof) unseen(now time.Duration) bool {
	return p.fresh(now) && p.status == unknown && p.detail == ReasonUnseen
}

func (p proof) fresh(now time.Duration) bool { return p.status != "" && now-p.at < p.ttl }

// now is the status that still counts: a proof that is too old proves nothing.
func (p proof) now(t time.Duration) string {
	if !p.fresh(t) {
		return unknown
	}
	return p.status
}

// facts is everything the visible state depends on.
type facts struct {
	phase    phase
	reason   string // why, for phases that need one
	mode     string // of the active connection
	required []string
	proofs   map[string]proof

	exitIP        string // status of the public address
	exitIPNeeded  bool   // block when it cannot be confirmed
	exitIPSkipped bool   // a person went on without it

	// lacks is why combined protection is not all there, although the checks
	// passed.
	lacks string

	// looking is until when nobody has to know yet whether the guard of the last
	// run works. Right after a start there is often no network to try it with.
	looking time.Duration

	// asking is set while the gateway has not said yet whether the way it gives
	// this computer is still the one the person chose.
	asking bool
}

// derive names the state. It never looks at anything but its arguments, so the
// same facts always look the same to a person.
func derive(f facts, now time.Duration) (state, reason string) {
	// Something that has to work does not. What that means for a person depends on
	// what applications can do, and only a guard that was looked at a moment ago
	// tells. Local filters stop stray name lookups and nothing else.
	stopped := func(reason string) (string, string) {
		guard := f.proofs[CheckBlock]
		switch {
		case f.mode == ModeFilters:
			return StateError, reason
		case guard.now(now) == pass && guard.shut:
			return StateBlocked, reason
		case guard.now(now) == pass:
			// They can use the tunnel and nothing beside it.
			return StateDegraded, reason
		case now < f.looking && guard.now(now) == unknown:
			return StateRecovering, reason
		case guard.unseen(now):
			return StateChecking, reason
		}
		return StateError, reason
	}
	switch f.phase {
	case phaseRecovering:
		return StateRecovering, f.reason
	case phaseConnecting:
		return StateConnecting, f.reason
	case phaseChecking:
		return StateChecking, f.reason
	case phasePaused:
		return StatePaused, ""
	case phaseDisconnecting:
		return StateDisconnecting, f.reason
	case phaseBlocked:
		return stopped(f.reason)
	case phaseFailed:
		return StateError, f.reason
	case phaseIdle:
		return StateOff, f.reason // why the last request did not work, if so
	}

	// The coordinator turns a wrong address into phaseBlocked once traffic is
	// really held. Until then, and in manual mode, traffic still flows.
	if f.exitIP == ipMismatch {
		return StateError, ReasonMismatch
	}
	waiting := false
	for _, c := range checkOrder {
		if !slices.Contains(f.required, c) {
			continue
		}
		p := f.proofs[c]
		status := p.now(now)
		if status == unsupported && (c == CheckV4 || c == CheckV6) {
			status = pass // checked: this family is closed
		}
		switch status {
		case pass:
		case failed:
			if p.reason != "" {
				return stopped(p.reason)
			}
			return stopped(checkReason[c])
		default:
			waiting = true
		}
	}
	if f.asking {
		return StateChecking, ReasonPath
	}
	if waiting {
		return StateChecking, f.reason
	}
	// A profile that is not strict goes on without a proof that nothing leaves
	// beside the tunnel. It is the one thing nobody may believe without one.
	if guard := f.proofs[CheckBlock]; f.mode != ModeFilters && guard.unseen(now) {
		return StateChecking, ReasonOffline
	} else if f.mode != ModeFilters && guard.now(now) == failed {
		return StateError, orElse(guard.reason, ReasonBlock)
	}
	// A check the profile does not depend on still has to be named when it
	// found something.
	optional := ""
	for _, c := range checkOrder {
		p := f.proofs[c]
		unproven := c == CheckBlock && f.mode != ModeFilters // the tunnel works, and nobody can tell what goes beside it
		if !slices.Contains(f.required, c) && (p.now(now) == failed || p.now(now) == unknown && p.fresh(now) && (p.reason != "" || unproven)) {
			optional = orElse(p.reason, checkReason[c])
			break
		}
	}
	confirmed := f.exitIP == ipVerified
	if f.exitIPNeeded && !confirmed && !f.exitIPSkipped {
		return StateError, ReasonVerifier // same as above
	}
	switch {
	case f.exitIPSkipped && !confirmed:
		return StateDegraded, ReasonUnconfirmed
	case f.exitIP == ipUnreachable || f.exitIP == ipStale:
		return StateDegraded, ReasonVerifier
	case f.lacks != "":
		return StateDegraded, f.lacks
	case optional != "":
		return StateDegraded, optional
	}
	switch f.mode {
	case ModeFilters:
		return StateLocalFilters, ""
	case ModeHome:
		return StateHome, ""
	}
	return StateExit, ""
}
