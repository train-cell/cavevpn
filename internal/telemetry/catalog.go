// Package telemetry measures the running connection for the person who uses
// it. Everything stays on this computer.
//
// Every value belongs to a series of a closed list and is a number. There is
// no field that could hold a name, an address or a domain, so none can end up
// in memory, on disk or in an export.
package telemetry

import "time"

// Kind says how readings combine into a bucket.
type Kind uint8

const (
	// Total is the amount added during a bucket: bytes moved, questions asked.
	Total Kind = iota + 1
	// Last keeps the most recent reading: an age, memory in use.
	Last
	// Lowest keeps the worst reading of a yes-or-no value, so that a short
	// failure stays visible after buckets are merged.
	Lowest
	// Spread is a histogram of durations. Its buckets add up before any
	// percentile is computed.
	Spread
)

func (k Kind) String() string {
	return [...]string{"", "total", "last", "lowest", "spread"}[k]
}

// Metric is one entry of the dictionary.
type Metric struct {
	Name string
	Unit string
	Kind Kind
	// Every is the pause between readings while a window is on screen, Idle
	// while none is. Zero means the value comes from events.
	Every, Idle time.Duration
	Source      string
}

// Series is a metric with one fixed combination of labels.
type Series struct {
	// ID is stored in the history file. It never changes its meaning; a
	// retired number is not used again.
	ID     uint8
	Metric *Metric
	Labels map[string]string
}

const (
	fast = 5 * time.Second
	slow = 30 * time.Second
	hand = 15 * time.Second
)

var (
	tunnelUp        = Metric{"vpn_tunnel_up", "ratio", Lowest, fast, slow, "tunnel interface"}
	handshakeAge    = Metric{"vpn_handshake_age_seconds", "seconds", Last, hand, slow, "WireGuard"}
	transfer        = Metric{"vpn_transfer_bytes_total", "bytes", Total, fast, slow, "WireGuard"}
	connectTime     = Metric{"vpn_connect_duration_seconds", "seconds", Spread, 0, 0, "connection attempts"}
	reconnects      = Metric{"vpn_reconnects_total", "count", Total, 0, 0, "connection state"}
	probeTime       = Metric{"vpn_probe_duration_seconds", "seconds", Spread, 0, 0, "health checks"}
	probeFails      = Metric{"vpn_probe_failures_total", "count", Total, 0, 0, "health checks"}
	dnsQueries      = Metric{"vpn_dns_queries_total", "count", Total, slow, slow, "resolver statistics"}
	dnsBlocked      = Metric{"vpn_dns_blocked_total", "count", Total, slow, slow, "resolver statistics"}
	dnsTime         = Metric{"vpn_dns_lookup_duration_seconds", "seconds", Spread, 0, 0, "DNS health check"}
	fwDrops         = Metric{"vpn_firewall_drops_total", "count", Total, slow, slow, "firewall counters"}
	protection      = Metric{"vpn_protection_check", "ratio", Lowest, 0, 0, "connection state"}
	rollbacks       = Metric{"vpn_policy_rollbacks_total", "count", Total, 0, 0, "policy changes"}
	filterAgeMetric = Metric{"vpn_filter_age_seconds", "seconds", Last, time.Hour, time.Hour, "filter lists"}
	processCPU      = Metric{"vpn_process_cpu_seconds_total", "seconds", Total, slow, slow, "agent process"}
	memory          = Metric{"vpn_memory_bytes", "bytes", Last, slow, slow, "agent process"}
)

type labels = map[string]string

// Catalog is the complete list. Its length is the limit on cardinality.
var Catalog = []Series{
	{1, &tunnelUp, labels{"leg": "local"}},
	{2, &tunnelUp, labels{"leg": "exit"}},
	{3, &handshakeAge, labels{"leg": "local"}},
	{4, &handshakeAge, labels{"leg": "exit"}},
	{5, &transfer, labels{"direction": "rx", "leg": "local"}},
	{6, &transfer, labels{"direction": "tx", "leg": "local"}},
	{7, &transfer, labels{"direction": "rx", "leg": "exit"}},
	{8, &transfer, labels{"direction": "tx", "leg": "exit"}},
	{10, &connectTime, labels{"outcome": "ok"}},
	{11, &connectTime, labels{"outcome": "error"}},
	{14, &reconnects, labels{"cause": "dns"}},
	{15, &reconnects, labels{"cause": "exit"}},
	{16, &reconnects, labels{"cause": "other"}},
	{20, &probeTime, labels{"family": "v4", "outcome": "ok"}},
	{21, &probeTime, labels{"family": "v6", "outcome": "ok"}},
	{22, &probeFails, labels{"family": "v4", "outcome": "error"}},
	{23, &probeFails, labels{"family": "v4", "outcome": "timeout"}},
	{24, &probeFails, labels{"family": "v6", "outcome": "error"}},
	{25, &probeFails, labels{"family": "v6", "outcome": "timeout"}},
	{30, &dnsQueries, labels{}},
	{31, &dnsBlocked, labels{}},
	{32, &dnsTime, labels{"outcome": "ok"}},
	{33, &dnsTime, labels{"outcome": "error"}},
	{34, &dnsTime, labels{"outcome": "timeout"}},
	{40, &fwDrops, labels{}},
	{41, &protection, labels{"check": "tunnel"}},
	{42, &protection, labels{"check": "dns"}},
	{43, &protection, labels{"check": "egress", "family": "v4"}},
	{44, &protection, labels{"check": "egress", "family": "v6"}},
	{45, &protection, labels{"check": "block"}},
	{46, &protection, labels{"check": "route"}},
	{47, &protection, labels{"check": "exit-address"}},
	{50, &rollbacks, labels{}},
	{51, &filterAgeMetric, labels{}},
	{52, &processCPU, labels{"process": "agent"}},
	{53, &memory, labels{"process": "agent"}},
}

// Indexes into the catalog, resolved once so that a wrong name fails at start.
var (
	byID = func() map[uint8]int {
		m := make(map[uint8]int, len(Catalog))
		for i, s := range Catalog {
			if _, twice := m[s.ID]; twice {
				panic("telemetry: a series number is used twice")
			}
			m[s.ID] = i
		}
		return m
	}()
	sQueries, sBlocked = at(30), at(31)
	sDrops             = at(40)
	sRollbacks         = at(50)
	sFilterAge         = at(51)
	sCPU, sMemory      = at(52), at(53)
)

func at(id uint8) int {
	i, ok := byID[id]
	if !ok {
		panic("telemetry: unknown series number")
	}
	return i
}

// leg is the part of the path this computer's own tunnel covers.
type leg struct{ up, age, rx, tx int }

var (
	toGateway = leg{at(1), at(3), at(5), at(6)}
	toExit    = leg{at(2), at(4), at(7), at(8)}
)
