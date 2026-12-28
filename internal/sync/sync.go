// Package sync implements snapshot cursoring, bounded event queues that coalesce
// noisy metrics without dropping terminal protection transitions, gap/stream
// resync (E01-03), stale-generation callback cancellation, and BE-09 error
// translation (P05-04).
package sync

import (
	"fmt"
	"strings"
)

type Event struct {
	StreamID   string
	Sequence   uint64
	Generation uint64
	Kind       string // "metrics.bytes" | "connection.state" | "policy.applied"
	Terminal   bool
	Payload    string
}

type Queue struct {
	events       []Event
	max          int
	stream       string
	lastSeq      uint64
	generation   uint64
	resyncNeeded bool
}

func NewQueue(max int, stream string, startSeq, generation uint64) *Queue {
	if max < 4 {
		max = 4
	}
	return &Queue{max: max, stream: stream, lastSeq: startSeq, generation: generation}
}

// Push validates streamId, sequence continuity, and generation.
//   - Duplicate / old sequences are ignored.
//   - Gaps (e.g. 40 -> 42) or streamId changes set resyncNeeded=true (E01-03).
//   - Stale generations are silently dropped.
//   - When full, coalesces/drops non-terminal metrics first; NEVER drops a
//     terminal protection event silently without triggering resync (E12-03).
func (q *Queue) Push(e Event) error {
	if e.Generation < q.generation {
		return nil // ignore stale generation callback
	}
	if e.StreamID != q.stream {
		q.resyncNeeded = true
		return fmt.Errorf("stream mismatch: resync required")
	}
	if e.Sequence <= q.lastSeq {
		return nil // duplicate / reordered old event ignored
	}
	if e.Sequence != q.lastSeq+1 {
		q.resyncNeeded = true
		return fmt.Errorf("sequence gap: got %d want %d (resync required)", e.Sequence, q.lastSeq+1)
	}
	q.lastSeq = e.Sequence

	// Coalesce consecutive non-terminal byte-transfer updates
	if !e.Terminal && e.Kind == "metrics.bytes" && len(q.events) > 0 {
		last := &q.events[len(q.events)-1]
		if !last.Terminal && last.Kind == "metrics.bytes" {
			*last = e
			return nil
		}
	}

	if len(q.events) >= q.max {
		dropped := false
		for i, ev := range q.events {
			if !ev.Terminal {
				q.events = append(q.events[:i], q.events[i+1:]...)
				dropped = true
				break
			}
		}
		if !dropped {
			// Queue filled entirely with terminal transitions -> force snapshot resync
			q.resyncNeeded = true
			q.events = q.events[1:]
		}
	}
	q.events = append(q.events, e)
	return nil
}

func (q *Queue) ResyncNeeded() bool { return q.resyncNeeded }

// ApplySnapshot resets the cursor atomically after fetching a full snapshot.
func (q *Queue) ApplySnapshot(stream string, seq, generation uint64) {
	q.stream = stream
	q.lastSeq = seq
	q.generation = generation
	q.events = nil
	q.resyncNeeded = false
}

func (q *Queue) Drain() []Event {
	out := append([]Event(nil), q.events...)
	q.events = nil
	return out
}

// Translate maps internal/OS errors to the closed BE-09 reason code set so raw
// native error strings NEVER leak into the renderer UI.
func Translate(err error) string {
	if err == nil {
		return ""
	}
	s := strings.ToLower(err.Error())
	switch {
	case strings.Contains(s, "permission_denied") || strings.Contains(s, "permission") || strings.Contains(s, "locked"):
		return "PERMISSION_DENIED"
	case strings.Contains(s, "policy_managed"):
		return "POLICY_MANAGED"
	case strings.Contains(s, "profile_unsupported") || strings.Contains(s, "unsupported"):
		return "PROFILE_UNSUPPORTED"
	case strings.Contains(s, "stale_revision") || strings.Contains(s, "revision") || strings.Contains(s, "conflict"):
		return "STALE_REVISION"
	case strings.Contains(s, "no_safe_exit"):
		return "NO_SAFE_EXIT"
	case strings.Contains(s, "dns_unavailable") || strings.Contains(s, "dns"):
		return "DNS_UNAVAILABLE"
	case strings.Contains(s, "exit_mismatch"):
		return "EXIT_MISMATCH"
	case strings.Contains(s, "verifier_unreachable"):
		return "VERIFIER_UNREACHABLE"
	case strings.Contains(s, "update_rejected") || strings.Contains(s, "signature"):
		return "UPDATE_REJECTED"
	case strings.Contains(s, "restore_conflict"):
		return "RESTORE_CONFLICT"
	case strings.Contains(s, "storage_full") || strings.Contains(s, "quota"):
		return "STORAGE_FULL"
	default:
		return "AGENT_UNREACHABLE"
	}
}
