package windows

import (
	"context"
	"errors"
	"net/netip"
	"time"
)

var (
	errNoWay   = errors.New("no network carries this kind of address")
	errUnclear = errors.New("Windows does not say what became of the packets")
)

// patience is how long Windows gets to note what it threw away. The note comes
// after the answer to the sender.
const patience = 2 * time.Second

// drop is a packet that Windows noted as thrown away.
type drop struct {
	at       time.Time
	protocol uint8
	to       netip.AddrPort
	filter   uint64 // the number of the filter that decided
}

// questions is what the check of the guard needs from Windows.
type questions interface {
	// send gives Windows one datagram. That it takes it means nothing.
	send(to netip.AddrPort) error
	// connect says whether a connection was refused at once. If not, a packet
	// left, whether somebody answered or not.
	connect(ctx context.Context, to netip.AddrPort) (refused bool, err error)
	drops() ([]drop, error)
	ours() (map[uint64]bool, error) // the numbers of our filters
}

// stops finds out what becomes of packets that must not leave. errBlocked means
// that our filters stopped them, nil that at least one left, errNoWay that there
// was nothing to try it with, and anything else that nobody knows.
//
// What the sender is told is not enough. Windows says "sent" about a datagram
// that it throws away, and another firewall can refuse a connection as well as
// we do. So both kinds have to be on the list of what Windows threw away, with
// the number of one of our filters.
func stops(ctx context.Context, q questions, to netip.AddrPort) error {
	before, err := q.ours()
	if err != nil {
		return errors.Join(errUnclear, err)
	}
	began := time.Now().Add(-time.Second) // the clock of the list is a little coarser
	// The datagram first. Once the connection is on the list, the datagram has had
	// more time than that.
	if err := q.send(to); err != nil {
		return err
	}
	refused, err := q.connect(ctx, to)
	if err != nil {
		return err
	}
	if !refused {
		return nil
	}
	end := time.Now().Add(patience)
	for {
		list, err := q.drops()
		if err != nil {
			return errors.Join(errUnclear, err)
		}
		now, err := q.ours() // they may have been written again in between
		if err != nil {
			return errors.Join(errUnclear, err)
		}
		listed, by := map[uint8]bool{}, map[uint8]bool{}
		for _, d := range list {
			if d.to == to && !d.at.Before(began) {
				listed[d.protocol] = true
				by[d.protocol] = by[d.protocol] || before[d.filter] || now[d.filter]
			}
		}
		if listed[protoTCP] && listed[protoUDP] {
			if by[protoTCP] && by[protoUDP] {
				return errBlocked
			}
			return errUnclear
		}
		if time.Now().After(end) {
			if listed[protoTCP] {
				return nil // Windows notes what it drops, and the datagram is not there
			}
			return errUnclear
		}
		select {
		case <-ctx.Done():
			return errors.Join(errUnclear, ctx.Err())
		case <-time.After(25 * time.Millisecond):
		}
	}
}
