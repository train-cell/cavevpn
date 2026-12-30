// Package nethelper is the privileged half of a gateway or exit server.
//
// It listens on a local socket, asks the operating system who is calling and
// offers a short, closed list of typed actions. Callers describe devices and
// policies. They never send rules, commands, paths or interface names. The
// helper validates each request against settings only root can write, applies
// it, checks the result and undoes it by itself when nobody confirms.
package nethelper

import (
	"encoding/json"
	"errors"
	"net/netip"
	"strings"
	"time"

	"github.com/train-cell/cavevpn/internal/netstate"
)

// Version of the socket protocol. Helper and daemon ship together, so another
// version means a half finished upgrade and is refused.
const Version = 1

// Actions.
const (
	OpHello       = "hello"
	OpStatus      = "status"
	OpWatch       = "watch"
	OpCheck       = "policy.check"
	OpApply       = "policy.apply"
	OpConfirm     = "policy.confirm"
	OpRollback    = "policy.rollback"
	OpReopen      = "group.reopen"
	OpPeerPut     = "peer.put"
	OpPeerRemove  = "peer.remove"
	OpPeerRevoke  = "peer.revoke"
	OpPeerSync    = "peer.sync"
	OpPeerList    = "peer.list"
	OpProbe       = "probe"
	OpAddress     = "address.check"
	OpExitPrepare = "exit.prepare" // root only from here on
	OpExitSave    = "exit.save"
	OpExitRemove  = "exit.remove"
	OpFilterPut   = "filter.put"
	OpRepair      = "repair"
	OpRules       = "rules.show"
)

// rootOnly actions deal with secrets, files or the whole machine. The daemon
// cannot ask for them.
var rootOnly = map[string]bool{
	OpExitPrepare: true, OpExitSave: true, OpExitRemove: true, OpFilterPut: true, OpRepair: true, OpRules: true,
}

type request struct {
	Version int             `json:"v"`
	ID      uint64          `json:"id"`
	Op      string          `json:"op"`
	Args    json.RawMessage `json:"args,omitempty"`
}

type response struct {
	ID     uint64          `json:"id,omitempty"`
	Code   string          `json:"code,omitempty"`
	Detail string          `json:"detail,omitempty"` // a fixed word, never system text
	Result json.RawMessage `json:"result,omitempty"`
	Event  *Event          `json:"event,omitempty"`
}

// Error is a refusal or failure with a code from the shared contract.
type Error struct {
	Code   string
	Detail string
	Cause  error // for the local journal and tests, never sent
}

func (e *Error) Error() string {
	if e.Detail != "" {
		return e.Code + ": " + e.Detail
	}
	return e.Code
}
func (e *Error) Unwrap() error { return e.Cause }

func fail(code, detail string) *Error { return &Error{Code: code, Detail: detail} }

// Refuse builds an Error. The detail is a fixed word the programs of a gateway
// agree on, never text from the system or from a person.
func Refuse(code, detail string) *Error { return fail(code, detail) }

// Code extracts the reason code of any error.
func Code(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	if errors.Is(err, netstate.ErrInvalid) {
		return "INVALID_REQUEST"
	}
	return "INTERNAL"
}

// Detail extracts the fixed word that narrows a reason code down.
func Detail(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Detail
	}
	return ""
}

// Hello identifies the machine to the daemon.
type Hello struct {
	Host      netstate.Host   `json:"host"`
	PublicKey string          `json:"publicKey"`
	Policy    netstate.Policy `json:"policy"` // the last confirmed one
	Exits     []netstate.Exit `json:"exits"`
	Revoked   []string        `json:"revoked"` // public keys that never return
}

// ApplyArgs asks for a new policy. ConfirmWithin is how long the helper waits
// for a confirmation before it goes back.
type ApplyArgs struct {
	ChangeID      string          `json:"changeId"`
	Policy        netstate.Policy `json:"policy"`
	ConfirmWithin time.Duration   `json:"confirmWithin"`
}

// ApplyResult is what really happened.
type ApplyResult struct {
	ChangeID  string        `json:"changeId"`
	Remaining time.Duration `json:"remaining"`
	AppliedAt time.Time     `json:"appliedAt"`
	Health    []Health      `json:"health"`
}

// ChangeArgs names a change.
type ChangeArgs struct {
	ChangeID string `json:"changeId"`
}

// Settled is how a change ended.
type Settled struct {
	ChangeID string    `json:"changeId"`
	Outcome  string    `json:"outcome"` // confirmed | rolled-back
	Reason   string    `json:"reason"`  // admin | timeout | restart | failed
	Revision uint64    `json:"revision"`
	At       time.Time `json:"at"`
	// Held are groups that stay without a path, because the version they
	// returned to protects less than the one that was running.
	Held []string `json:"held,omitempty"`
}

// PeerArgs carries one device.
type PeerArgs struct {
	Peer netstate.Peer `json:"peer"`
	// ReplacesKey is set when a device changes its key. The old one is refused
	// for good.
	ReplacesKey string `json:"replacesKey,omitempty"`
}

// PeerIDArgs names a device.
type PeerIDArgs struct {
	ID string `json:"id"`
}

// SyncArgs carries every device the daemon knows. Revoked ones stay out.
type SyncArgs struct {
	Peers []netstate.Peer `json:"peers"`
}

// ProfileArgs names a profile.
type ProfileArgs struct {
	ProfileID string `json:"profileId"`
}

// GroupArgs names a group of devices.
type GroupArgs struct {
	GroupID string `json:"groupId"`
}

// ExitIP is the answer per family. A family that was not carried or did not
// answer has a code instead of an address.
type ExitIP struct {
	V4         netip.Addr `json:"v4,omitzero"`
	V6         netip.Addr `json:"v6,omitzero"`
	Code4      string     `json:"code4,omitempty"`
	Code6      string     `json:"code6,omitempty"`
	ObservedAt time.Time  `json:"observedAt"`
}

// ExitSaveArgs stores an exit. PrivateKey is present only for a profile from a
// provider. For an own server the key was made by OpExitPrepare.
type ExitSaveArgs struct {
	Exit         netstate.Exit `json:"exit"`
	PrivateKey   []byte        `json:"privateKey,omitempty"`
	PresharedKey []byte        `json:"presharedKey,omitempty"`
}

// KeyResult returns a public key.
type KeyResult struct {
	PublicKey string `json:"publicKey"`
	Code      string `json:"code"`
}

// FilterArgs replaces one filter list.
type FilterArgs struct {
	Category string   `json:"category"`
	Source   string   `json:"source"`
	License  string   `json:"license"`
	Version  string   `json:"version"`
	Domains  []string `json:"domains"`
}

// RulesResult is the exact text of the rules, for the console.
type RulesResult struct {
	Main       string            `json:"main"`
	Namespaces map[string]string `json:"namespaces"`
}

// Filter describes one installed list.
type Filter struct {
	Category  string    `json:"category"`
	State     string    `json:"state"` // ready | needs-download
	Rules     int       `json:"rules"`
	Source    string    `json:"source"`
	License   string    `json:"license"`
	Version   string    `json:"version"`
	Hash      string    `json:"hash"`
	UpdatedAt time.Time `json:"updatedAt,omitzero"`
}

// Finding is one observed fact with its age.
type Finding struct {
	Status string    `json:"status"` // pass | fail | unknown | unsupported
	Code   string    `json:"code,omitempty"`
	At     time.Time `json:"at,omitzero"`
	// Missing names the families, "ipv4" or "ipv6", that still have no right
	// answer of their own while the other one has.
	Missing []string `json:"missing,omitempty"`
}

// Health is what the helper saw for one profile.
type Health struct {
	ProfileID string `json:"profileId"`
	// Gate is open, or closed because protection is missing right now, or
	// unknown because the kernel did not accept the last change of it.
	Gate     string  `json:"gate"`
	Resolver Finding `json:"resolver"` // answers names
	Filters  Finding `json:"filters"`  // every chosen filter answered its check
	Upstream Finding `json:"upstream"` // the encrypted resolver answered, validated
	Tunnel   Finding `json:"tunnel"`   // second tunnel, external profiles only
	Route    Finding `json:"route"`    // no way out except the intended one
	IPv4     Finding `json:"ipv4"`
	IPv6     Finding `json:"ipv6"`
	// Address compares what the owner's service sees with what the exit
	// declared. Unknown while no service was chosen.
	Address Finding `json:"address"`
	// UpstreamMs is how long the encrypted resolver took to answer, zero when
	// it did not.
	UpstreamMs float64 `json:"upstreamMs"`
}

// Local reports whether everything that depends on this machine and its second
// tunnel is in order.
func (h Health) Local() bool {
	for _, f := range []Finding{h.Resolver, h.Filters, h.Tunnel, h.Route} {
		if f.Status != "pass" && f.Status != "unsupported" {
			return false
		}
	}
	return true
}

// missing names what is not proven, with the reason, for the log.
func (h Health) missing() []string {
	var out []string
	for _, x := range []struct {
		name string
		Finding
	}{{"resolver", h.Resolver}, {"filters", h.Filters}, {"upstream", h.Upstream}, {"tunnel", h.Tunnel}, {"route", h.Route}, {"address", h.Address}} {
		if x.Status != "pass" && x.Status != "unsupported" && (x.name != "address" || x.Status == "fail") {
			out = append(out, strings.TrimSuffix(x.name+"="+x.Status+"/"+x.Code, "/"))
		}
	}
	return out
}

// PeerStatus is what the kernel knows about a device.
type PeerStatus struct {
	ID            string    `json:"id"`
	InKernel      bool      `json:"inKernel"`
	LastHandshake time.Time `json:"lastHandshake,omitzero"`
	Rx            uint64    `json:"rx"`
	Tx            uint64    `json:"tx"`
}

// ResolverStats are totals since the resolver started. Nil means not available.
type ResolverStats struct {
	ProfileID string  `json:"profileId"`
	Queries   *uint64 `json:"queries"`
	Blocked   *uint64 `json:"blocked"`
}

// Status is read from the system, not from memory of what was requested.
type Status struct {
	At          time.Time         `json:"at"`
	RunID       string            `json:"runId"` // counters may restart when it changes
	Revision    uint64            `json:"revision"`
	TunnelUp    bool              `json:"tunnelUp"`
	RulesIntact *bool             `json:"rulesIntact"`
	Peers       []PeerStatus      `json:"peers"`
	Unknown     int               `json:"unknown"` // devices in the kernel nobody asked for
	Health      []Health          `json:"health"`
	Held        []string          `json:"held"` // groups that wait for a decision
	Drops       map[string]uint64 `json:"drops"`
	Resolvers   []ResolverStats   `json:"resolvers"`
	Filters     []Filter          `json:"filters"`
	Exits       []netstate.Exit   `json:"exits"`
	Seen        map[string]ExitIP `json:"seen"` // by exit, what websites see
	Pending     *PendingStatus    `json:"pending"`
	LastSettled *Settled          `json:"lastSettled"`
	// SetAside names damaged files that were replaced and kept.
	SetAside    []string `json:"setAside,omitempty"`
	CPUSeconds  float64  `json:"cpuSeconds"`
	MemoryBytes uint64   `json:"memoryBytes"`
}

// PendingStatus is a change that waits for its confirmation.
type PendingStatus struct {
	ChangeID  string        `json:"changeId"`
	Revision  uint64        `json:"revision"`
	Remaining time.Duration `json:"remaining"`
	AppliedAt time.Time     `json:"appliedAt"`
}

// Event tells a watcher that something changed. It carries no details beyond
// the change that settled: the watcher asks for the status.
type Event struct {
	Kind    string   `json:"kind"` // settled | health | policy | rules
	Settled *Settled `json:"settled,omitempty"`
}
