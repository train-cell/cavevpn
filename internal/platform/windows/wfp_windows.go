package windows

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"github.com/tailscale/wf"
	"golang.org/x/sys/windows"
)

// The provider and the sublayer are our ownership marks. A later process that
// knows nothing finds every filter by them.
var (
	providerID = wf.ProviderID{Data1: 0x7c4d6f12, Data2: 0x2d40, Data3: 0x4a8e, Data4: [8]byte{0x9b, 0x7a, 0x0f, 0x1d, 0x5a, 0x2b, 0x3c, 0x4e}}
	sublayerID = wf.SublayerID{Data1: 0x8e5f7023, Data2: 0x3e51, Data3: 0x4b9f, Data4: [8]byte{0xac, 0x8b, 0x10, 0x2e, 0x6b, 0x3c, 0x4d, 0x5f}}
)

const (
	filterPrefix = "cavevpn: "
	bootPrefix   = "cavevpn boot: "

	fwpNotFoundFilter   = 0x80320003
	fwpNotFoundSublayer = 0x80320007
	fwpNotFoundProvider = 0x80320005
	fwpInUse            = 0x8032000A
)

// earlyID names the filters that are active before the filtering service runs.
// The service does not list them, so a later process can only find them when
// their keys are known: they count up from zero without a gap.
func earlyID(n int) wf.RuleID {
	return wf.RuleID{Data1: 0x3d1b8a40, Data2: 0x5c92, Data3: 0x4e17, Data4: [8]byte{0xa8, 0x26, 0xca, 0xfe, 0, 0, byte(n >> 8), byte(n)}}
}

var layers = map[layer]wf.LayerID{
	connectV4: wf.LayerALEAuthConnectV4, connectV6: wf.LayerALEAuthConnectV6,
	acceptV4: wf.LayerALEAuthRecvAcceptV4, acceptV6: wf.LayerALEAuthRecvAcceptV6,
	forwardV4: wf.LayerIPForwardV4, forwardV6: wf.LayerIPForwardV6,
	packetV4: wf.LayerOutboundTransportV4, packetV6: wf.LayerOutboundTransportV6,
}

func isCode(err error, codes ...uint32) bool {
	var e windows.Errno
	if !errors.As(err, &e) {
		return false
	}
	for _, c := range codes {
		if uint32(e) == c {
			return true
		}
	}
	return false
}

func session() (*wf.Session, error) {
	// Not dynamic: the filters must outlive a crash of this process.
	return wf.New(&wf.Options{Name: "Cave VPN", Description: "Keeps traffic inside the tunnel"})
}

func (s *system) filters() (filterState, error) {
	var st filterState
	w, err := session()
	if err != nil {
		return st, err
	}
	defer w.Close()
	rules, err := w.Rules()
	if err != nil {
		return st, err
	}
	for _, r := range rules {
		switch {
		case r.Provider != providerID:
			if r.Sublayer == sublayerID {
				st.foreign++
			}
		case strings.HasPrefix(r.Name, bootPrefix):
			st.boot++
		default:
			st.ids = append(st.ids, windows.GUID(r.ID).String())
		}
	}
	return st, nil
}

// setFilters replaces everything in one transaction, so no packet ever meets a
// half-written guard.
func (s *system) setFilters(run, boot []filter, announce func(ids []string)) error {
	w, err := session()
	if err != nil {
		return err
	}
	defer w.Close()
	rules, err := s.build(run, filterPrefix, false)
	if err != nil {
		return err
	}
	stay, err := s.build(boot, bootPrefix, true)
	if err != nil {
		return err
	}
	var ids []string
	for _, r := range rules {
		ids = append(ids, windows.GUID(r.ID).String())
	}
	announce(ids)
	return transact(w, func() error {
		if err := addOwner(w); err != nil {
			return err
		}
		if err := deleteOwned(w, ""); err != nil {
			return err
		}
		for _, r := range append(rules, stay...) {
			if err := w.AddRule(r); err != nil {
				return fmt.Errorf("filter %q: %w", r.Name, err)
			}
		}
		return nil
	})
}

func transact(w *wf.Session, f func() error) error {
	tx, err := w.BeginTransaction()
	if err != nil {
		return err
	}
	if err := f(); err != nil {
		return errors.Join(err, tx.Abort())
	}
	return tx.Commit()
}

func addOwner(w *wf.Session) error {
	providers, err := w.Providers()
	if err != nil {
		return err
	}
	have := false
	for _, p := range providers {
		have = have || p.ID == providerID
	}
	if !have {
		// Without a service name: filters that depend on a running service would
		// open the network when it crashes.
		if err := w.AddProvider(&wf.Provider{ID: providerID, Name: "Cave VPN", Persistent: true}); err != nil {
			return err
		}
	}
	subs, err := w.Sublayers()
	if err != nil {
		return err
	}
	for _, l := range subs {
		if l.ID == sublayerID {
			return nil
		}
	}
	return w.AddSublayer(&wf.Sublayer{ID: sublayerID, Name: "Cave VPN", Provider: providerID, Persistent: true, Weight: 0xffff})
}

// deleteOwned deletes the filters whose name starts with prefix, and always the
// early ones, because both kinds of calls want them gone.
func deleteOwned(w *wf.Session, prefix string) error {
	rules, err := w.Rules()
	if err != nil {
		return err
	}
	for _, r := range rules {
		if r.Provider == providerID && strings.HasPrefix(r.Name, prefix) {
			if err := w.DeleteRule(r.ID); err != nil && !isCode(err, fwpNotFoundFilter) {
				return err
			}
		}
	}
	for n := 0; ; n++ {
		if err := w.DeleteRule(earlyID(n)); isCode(err, fwpNotFoundFilter) {
			return nil
		} else if err != nil {
			return err
		}
	}
}

func (s *system) clearBoot() error {
	w, err := session()
	if err != nil {
		return err
	}
	defer w.Close()
	return transact(w, func() error { return deleteOwned(w, bootPrefix) })
}

func (s *system) clearFilters() error {
	w, err := session()
	if err != nil {
		return err
	}
	defer w.Close()
	if err := transact(w, func() error { return deleteOwned(w, "") }); err != nil {
		return err
	}
	// A second step, because the sublayer stays when another program uses it.
	err = transact(w, func() error {
		if err := w.DeleteSublayer(sublayerID); err != nil && !isCode(err, fwpNotFoundSublayer) {
			return err
		}
		if err := w.DeleteProvider(providerID); err != nil && !isCode(err, fwpNotFoundProvider) {
			return err
		}
		return nil
	})
	if isCode(err, fwpInUse) {
		return errForeignFilters
	}
	return err
}

// build turns plain filters into the form of the library. Filters for the next
// start exist twice: one set is active before the filtering service runs, the
// other from then on.
func (s *system) build(fs []filter, prefix string, boot bool) ([]*wf.Rule, error) {
	var out []*wf.Rule
	for n, f := range fs {
		m, err := s.match(f)
		if err != nil {
			return nil, err
		}
		for _, early := range []bool{false, true} {
			if early && !boot {
				continue
			}
			id := earlyID(n)
			if !early {
				g, err := windows.GenerateGUID()
				if err != nil {
					return nil, err
				}
				id = wf.RuleID(g)
			}
			r := &wf.Rule{ID: id, Name: prefix + f.name, Layer: layers[f.layer], Sublayer: sublayerID, Provider: providerID,
				Weight: f.weight, Conditions: m, Action: wf.ActionBlock, HardAction: true, Persistent: boot && !early, BootTime: early}
			if f.permit {
				// A soft permit: the firewall of the person may still say no.
				r.Action, r.HardAction = wf.ActionPermit, false
			}
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *system) match(f filter) ([]*wf.Match, error) {
	var m []*wf.Match
	add := func(field wf.FieldID, op wf.MatchType, v any) {
		m = append(m, &wf.Match{Field: field, Op: op, Value: v})
	}
	link := wf.FieldIPLocalInterface
	if f.layer.forward() {
		link = wf.FieldIPForwardInterface
	}
	if f.loopback {
		add(wf.FieldFlags, wf.MatchTypeFlagsAllSet, wf.ConditionFlagIsLoopback)
	}
	if f.onLink != 0 {
		add(link, wf.MatchTypeEqual, f.onLink)
	}
	if f.notOnLink != 0 {
		add(link, wf.MatchTypeNotEqual, f.notOnLink)
	}
	if f.arrivedOn != 0 {
		add(wf.FieldIPArrivalInterface, wf.MatchTypeEqual, f.arrivedOn)
	}
	if f.remote.IsValid() {
		add(wf.FieldIPRemoteAddress, wf.MatchTypeEqual, f.remote)
	}
	if f.local.IsValid() {
		add(wf.FieldIPLocalAddress, wf.MatchTypeEqual, netip.PrefixFrom(f.local, f.local.BitLen()))
	}
	if f.protocol != 0 {
		add(wf.FieldIPProtocol, wf.MatchTypeEqual, wf.IPProto(f.protocol))
	}
	// For ICMP the platform keeps the type where the local port would be.
	if f.icmpType >= 0 {
		add(wf.FieldIPLocalPort, wf.MatchTypeEqual, uint16(f.icmpType))
	} else if f.localPort != 0 {
		add(wf.FieldIPLocalPort, wf.MatchTypeEqual, f.localPort)
	}
	if f.remotePort != 0 {
		add(wf.FieldIPRemotePort, wf.MatchTypeEqual, f.remotePort)
	}
	if f.who == anyone {
		return m, nil
	}
	programs, account := []string{s.self}, "SY"
	if f.who == resolver {
		programs, account = []string{s.self, s.resolver}, "LS"
	}
	for _, p := range programs { // conditions on the same field are alternatives
		if p == s.resolver && CheckProgram(p) != nil {
			continue // not installed, or somebody else could have exchanged it
		}
		id, err := wf.AppID(p)
		if err != nil {
			return nil, err
		}
		add(wf.FieldALEAppID, wf.MatchTypeEqual, id)
	}
	sd, err := windows.SecurityDescriptorFromString("O:SYG:SYD:(A;;CC;;;" + account + ")")
	if err != nil {
		return nil, err
	}
	add(wf.FieldALEUserID, wf.MatchTypeEqual, sd)
	return m, nil
}
