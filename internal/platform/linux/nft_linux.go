package linux

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/nftables"
	"github.com/google/nftables/binaryutil"
	"github.com/google/nftables/expr"
	"github.com/google/nftables/userdata"
	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"

	"github.com/train-cell/cavevpn/internal/policy"
)

const (
	ownerPrefix  = "owner_"
	chainLeaving = "leaving"
	chainArrives = "arriving"
	chainAnswers = "answering"
	chainNames   = "asking"
	setPrefix    = "lease_"
	// rulePrefix starts the comment of every rule we write, so that a rule
	// somebody added to our table can be told apart.
	rulePrefix = "cavevpn: "
	// metaTimeNS is NFT_META_TIME_NS. The library has no name for it.
	metaTimeNS = expr.MetaKey(30)
)

var errForeignTable = errors.New("a table with our name belongs to something else")

// guardOptions are the parts of the guard that depend on this machine.
type guardOptions struct {
	// Endpoints lets replies from the exit pass strict reverse path filtering.
	Endpoints []netip.AddrPort
	// Accounts maps the senders a rule can name to user numbers.
	Accounts map[policy.Account]uint32
	// Hold leaves out everything that lets an older flow continue.
	Hold bool
	// Inside are the links that end within this computer.
	Inside []insideNet
}

// liveGuard is what the kernel has right now.
type liveGuard struct {
	Exists bool
	Ours   bool
	Epoch  string
	// Digest covers chains, policies and rules, not counters or leases that
	// may end on their own.
	Digest     string
	Leases     []string
	Blocks     bool
	GuardDrops uint64
	DNSDrops   uint64
	// Refused counts packets that came through the tunnel, or to its address
	// from elsewhere, and that nobody here had asked for.
	Refused uint64
}

// applyGuard replaces our table in one kernel transaction. There is no moment
// without rules: packets see the old table or the new one. announce hears the
// digest that the new table will have before the kernel gets it.
func applyGuard(g policy.Guard, o guardOptions, now time.Time, announce func(before liveGuard, next string)) (liveGuard, error) {
	before, err := readGuard()
	if err != nil {
		return liveGuard{}, err
	}
	if before.Exists && !before.Ours {
		return liveGuard{}, errForeignTable
	}
	epoch := before.Epoch
	if epoch == "" {
		var b [8]byte
		if _, err := rand.Read(b[:]); err != nil {
			return liveGuard{}, err
		}
		epoch = hex.EncodeToString(b[:])
	}

	c, err := nftables.New()
	if err != nil {
		return liveGuard{}, err
	}
	t := &nftables.Table{Name: tableName, Family: nftables.TableFamilyINet}
	c.AddTable(t)
	c.DelTable(t)
	t = c.AddTable(&nftables.Table{Name: tableName, Family: nftables.TableFamilyINet})
	c.AddObj(&nftables.CounterObj{Table: t, Name: ownerPrefix + epoch})
	// Carry the counts over, so replacing the rules does not look like a reset.
	c.AddObj(&nftables.CounterObj{Table: t, Name: policy.CounterGuard, Packets: before.GuardDrops})
	c.AddObj(&nftables.CounterObj{Table: t, Name: policy.CounterDNS, Packets: before.DNSDrops})
	c.AddObj(&nftables.CounterObj{Table: t, Name: policy.CounterArrival, Packets: before.Refused})

	// After every other hook, where the outgoing link is final. A rule earlier
	// in the path could still be followed by a reroute.
	verdict := nftables.ChainPolicyAccept
	if g.Block {
		verdict = nftables.ChainPolicyDrop
	}
	prio := nftables.ChainPriority(1000)
	b := &builder{conn: c, table: t, now: now, accounts: o.Accounts, rules: map[string][]*nftables.Rule{}}
	b.open(&nftables.Chain{Name: chainLeaving, Type: nftables.ChainTypeFilter,
		Hooknum: nftables.ChainHookPostrouting, Priority: &prio, Policy: &verdict})
	for _, a := range g.Protect {
		e := ifname(expr.MetaKeyOIFNAME, tunnelLink, false)
		e = append(e, ifname(expr.MetaKeyOIFNAME, "lo", false)...)
		e = append(e, family(a)...)
		e = append(e, address(a, true, a.BitLen())...)
		b.add("tunnel-address", append(e, drop(policy.CounterGuard)...)...)
	}
	for _, r := range g.Rules {
		if r.Link == policy.LinkInside {
			b.inside(r, o)
			continue
		}
		b.rule(r)
	}
	if g.Block {
		b.add("default", drop(policy.CounterGuard)...)
	}

	if len(g.Protect) > 0 {
		accept := nftables.ChainPolicyAccept
		b.open(&nftables.Chain{Name: chainArrives, Type: nftables.ChainTypeFilter,
			Hooknum: nftables.ChainHookPrerouting, Priority: nftables.ChainPriorityRaw, Policy: &accept})
		for _, ep := range o.Endpoints {
			e := family(ep.Addr())
			e = append(e, l4proto("udp")...)
			e = append(e, address(ep.Addr(), true, ep.Addr().BitLen())...)
			e = append(e, port(0, ep.Port())...)
			e = append(e, &expr.Immediate{Register: 1, Data: binaryutil.NativeEndian.PutUint32(transportMark)},
				&expr.Meta{Key: expr.MetaKeyMARK, SourceRegister: true, Register: 1})
			b.add("exit-replies", e...)
		}
		for _, a := range g.Protect {
			e := ifname(expr.MetaKeyIIFNAME, tunnelLink, false)
			e = append(e, ifname(expr.MetaKeyIIFNAME, "lo", false)...)
			e = append(e, family(a)...)
			e = append(e, address(a, false, a.BitLen())...)
			b.add("tunnel-address", append(e, drop(policy.CounterArrival)...)...)
		}
	}
	if g.AnswersOnly {
		// Right after the kernel has found the connection of a packet, and before
		// anything can give it another destination. So it does not matter whether
		// it wants to reach a program here, a published port of a container or a
		// place that this computer forwards to.
		accept, prio := nftables.ChainPolicyAccept, nftables.ChainPriorityMangle
		b.open(&nftables.Chain{Name: chainAnswers, Type: nftables.ChainTypeFilter,
			Hooknum: nftables.ChainHookPrerouting, Priority: prio, Policy: &accept})
		b.answers()
	}
	if len(g.Names) > 0 && len(o.Inside) > 0 {
		// Before the rules of a container engine. The first translation counts.
		accept, prio := nftables.ChainPolicyAccept, *nftables.ChainPriorityNATDest-10
		b.open(&nftables.Chain{Name: chainNames, Type: nftables.ChainTypeNAT,
			Hooknum: nftables.ChainHookPrerouting, Priority: &prio, Policy: &accept})
		b.names(g.Names, o.Inside)
	}
	if b.err != nil {
		return liveGuard{}, b.err
	}
	next, err := digestOf(b.chains, func(ch *nftables.Chain) ([]*nftables.Rule, error) { return b.rules[ch.Name], nil })
	if err != nil {
		return liveGuard{}, err
	}
	announce(before, next)
	if err := c.Flush(); err != nil {
		return liveGuard{}, err
	}
	return readGuard()
}

func removeGuard() error {
	live, err := readGuard()
	if err != nil || !live.Exists {
		return err
	}
	if !live.Ours {
		return errForeignTable
	}
	c, err := nftables.New()
	if err != nil {
		return err
	}
	c.DelTable(&nftables.Table{Name: tableName, Family: nftables.TableFamilyINet})
	return c.Flush()
}

// clearGuard removes the guard even when another program put something into our
// table. Then only our own rules go, so the network opens again, and the rest
// stays and is reported as foreign.
func clearGuard() error {
	live, err := readGuard()
	if err != nil || !live.Exists {
		return err
	}
	if !live.Ours {
		return errForeignTable
	}
	c, err := nftables.New()
	if err != nil {
		return err
	}
	t, err := findTable(c)
	if err != nil || t == nil {
		return err
	}
	chains, err := c.ListChainsOfTableFamily(nftables.TableFamilyINet)
	if err != nil {
		return err
	}
	foreign := false
	var after []func()
	for _, ch := range chains {
		if ch.Table == nil || ch.Table.Name != tableName {
			continue
		}
		rules, err := c.GetRules(t, ch)
		if err != nil {
			return err
		}
		// A chain with our rules is ours, also when a later version made it and
		// its name says nothing here. An empty one tells nobody whose it is.
		kept := len(rules) == 0 && !slices.Contains([]string{chainLeaving, chainArrives, chainAnswers, chainNames}, ch.Name)
		for _, r := range rules {
			if name, ok := userdata.GetString(r.UserData, userdata.TypeComment); ok && strings.HasPrefix(name, rulePrefix) {
				if err := c.DelRule(r); err != nil {
					return err
				}
			} else {
				kept = true
			}
		}
		if !kept {
			after = append(after, func() { c.DelChain(ch) })
			continue
		}
		foreign = true
		if ch.Name == chainLeaving {
			open := nftables.ChainPolicyAccept
			ch.Policy = &open
			after = append(after, func() { c.AddChain(ch) })
		}
	}
	if !foreign {
		return removeGuard()
	}
	for _, f := range after {
		f()
	}
	sets, err := c.GetSets(t)
	if err != nil {
		return err
	}
	for _, s := range sets {
		if strings.HasPrefix(s.Name, setPrefix) {
			c.DelSet(s)
		}
	}
	c.DeleteObject(&nftables.CounterObj{Table: t, Name: ownerPrefix + live.Epoch})
	if err := c.Flush(); err != nil {
		return err
	}
	// The foreign rule may use one of our counters. Then the counter stays.
	for _, name := range []string{policy.CounterGuard, policy.CounterDNS, policy.CounterArrival} {
		c.DeleteObject(&nftables.CounterObj{Table: t, Name: name})
		_ = c.Flush()
	}
	return errForeignTable
}

type builder struct {
	conn   *nftables.Conn
	table  *nftables.Table
	chain  *nftables.Chain
	now    time.Time
	leases int
	err    error

	accounts map[policy.Account]uint32

	// What the kernel will get, to know its digest before.
	chains []*nftables.Chain
	rules  map[string][]*nftables.Rule
}

// open begins a chain. The rules that follow go into it.
func (b *builder) open(c *nftables.Chain) {
	c.Table = b.table
	b.chain = b.conn.AddChain(c)
	b.chains = append(b.chains, c)
}

func (b *builder) add(name string, e ...expr.Any) {
	r := b.conn.AddRule(&nftables.Rule{Table: b.table, Chain: b.chain, Exprs: e,
		UserData: userdata.AppendString(nil, userdata.TypeComment, rulePrefix+name)})
	b.rules[b.chain.Name] = append(b.rules[b.chain.Name], r)
}

// answers writes what DecideArrival says about the tunnel. "Related" alone would
// be too much: a helper for an old protocol can make the kernel expect a new
// connection from outside, and call it related. Only errors about an open
// connection count.
func (b *builder) answers() {
	from := ifname(expr.MetaKeyIIFNAME, tunnelLink, true)
	accept := &expr.Verdict{Kind: expr.VerdictAccept}
	b.add("answers", slices.Concat(from, tracked(expr.CtStateBitESTABLISHED), []expr.Any{accept})...)
	for _, f := range []struct {
		protocol string
		types    []uint8
	}{{"icmp", policy.ErrorsV4}, {"icmpv6", policy.ErrorsV6}} {
		for _, t := range f.types {
			b.add("errors", slices.Concat(from, l4proto(f.protocol), icmpType(t), tracked(expr.CtStateBitRELATED), []expr.Any{accept})...)
		}
	}
	b.add("unasked", append(from, drop(policy.CounterArrival)...)...)
}

// names sends questions from containers to the chosen resolver. One to this
// computer or to another container stays what it is, and so does one that
// already goes to the right place.
func (b *builder) names(servers []netip.Addr, nets []insideNet) {
	accept := &expr.Verdict{Kind: expr.VerdictAccept}
	b.add("names-here", &expr.Fib{Register: 1, FlagDADDR: true, ResultADDRTYPE: true},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: binaryutil.NativeEndian.PutUint32(unix.RTN_LOCAL)}, accept)
	keep := []netip.Prefix{}
	for _, s := range servers {
		keep = append(keep, netip.PrefixFrom(s, s.BitLen()))
	}
	for _, n := range nets {
		for _, r := range n.routes {
			keep = append(keep, r.to)
		}
	}
	for _, p := range keep {
		b.add("names-here", slices.Concat(family(p.Addr()), address(p.Addr(), false, p.Bits()), []expr.Any{accept})...)
	}
	seen := map[bool]bool{}
	for _, s := range servers {
		if seen[s.Is6()] {
			continue // the first of each family
		}
		seen[s.Is6()] = true
		to := &expr.NAT{Type: expr.NATTypeDestNAT, Family: unix.NFPROTO_IPV4, RegAddrMin: 1, RegAddrMax: 1}
		if s.Is6() {
			to.Family = unix.NFPROTO_IPV6
		}
		for _, n := range nets {
			for _, proto := range []string{"udp", "tcp"} {
				b.add("names", slices.Concat(linkNumber(expr.MetaKeyIIF, n.index), family(s), l4proto(proto), port(2, 53),
					[]expr.Any{&expr.Immediate{Register: 1, Data: s.AsSlice()}, to})...)
			}
		}
	}
}

func linkNumber(key expr.MetaKey, index int) []expr.Any {
	return []expr.Any{&expr.Meta{Key: key, Register: 1},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: binaryutil.NativeEndian.PutUint32(uint32(index))}}
}

// tracked matches when the kernel has the packet's connection in one of states.
func tracked(states uint32) []expr.Any {
	return []expr.Any{
		&expr.Ct{Key: expr.CtKeySTATE, Register: 1},
		&expr.Bitwise{SourceRegister: 1, DestRegister: 1, Len: 4,
			Mask: binaryutil.NativeEndian.PutUint32(states), Xor: binaryutil.NativeEndian.PutUint32(0)},
		&expr.Cmp{Op: expr.CmpOpNeq, Register: 1, Data: []byte{0, 0, 0, 0}},
	}
}

func icmpType(t uint8) []expr.Any {
	return []expr.Any{
		&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseTransportHeader, Offset: 0, Len: 1},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{t}},
	}
}

// inside names links by their number. A name can be given to another link, a
// number is not used twice.
func (b *builder) inside(r policy.Rule, o guardOptions) {
	for _, n := range o.Inside {
		to := linkNumber(expr.MetaKeyOIF, n.index)
		if o.Hold { // what an unchecked exit sends waits like everything else
			to = append(to, ifname(expr.MetaKeyIIFNAME, tunnelLink, false)...)
		}
		b.add(r.Name, append(to, &expr.Verdict{Kind: expr.VerdictAccept})...)
	}
}

// rule expands one policy rule into kernel rules, one per sender, address and
// ICMP type.
func (b *builder) rule(r policy.Rule) {
	if len(r.From) == 0 {
		b.sentBy(r, nil)
		return
	}
	for _, who := range r.From {
		uid, ok := b.accounts[who]
		if !ok {
			if !r.Accept {
				b.err = errors.New("a rule that blocks names an unknown account")
			}
			continue // nobody has this account, so there is nobody to allow
		}
		// Packets without a local sender, such as forwarded ones, never match.
		b.sentBy(r, []expr.Any{&expr.Meta{Key: expr.MetaKeySKUID, Register: 1},
			&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: binaryutil.NativeEndian.PutUint32(uid)}})
	}
}

func (b *builder) sentBy(r policy.Rule, sender []expr.Any) {
	remotes := r.Remote
	if len(remotes) == 0 {
		remotes = []netip.Prefix{{}}
	}
	types := r.ICMPTypes
	if len(types) == 0 {
		types = []uint8{0}
	}
	for _, remote := range remotes {
		for _, icmp := range types {
			var e []expr.Any
			switch r.Link {
			case policy.LinkLoopback:
				e = append(e, ifname(expr.MetaKeyOIFNAME, "lo", true)...)
			case policy.LinkTunnel:
				e = append(e, ifname(expr.MetaKeyOIFNAME, tunnelLink, true)...)
			case policy.LinkOutside:
			default:
				b.err = errors.New("a rule for an unknown kind of link") // it would match every one
				return
			}
			e = append(e, sender...)
			if r.Transport {
				e = append(e, &expr.Meta{Key: expr.MetaKeyMARK, Register: 1},
					&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: binaryutil.NativeEndian.PutUint32(transportMark)})
			}
			switch {
			case remote.IsValid():
				e = append(e, family(remote.Addr())...)
			case r.Family != policy.FamilyAny:
				e = append(e, nfproto(r.Family == policy.FamilyV6)...)
			}
			if r.Protocol != "" {
				e = append(e, l4proto(r.Protocol)...)
			}
			if len(r.ICMPTypes) > 0 {
				e = append(e, icmpType(icmp)...)
			}
			if r.HopLimit != 0 {
				e = append(e, &expr.Payload{DestRegister: 1, Base: expr.PayloadBaseNetworkHeader, Offset: 7, Len: 1},
					&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{r.HopLimit}})
			}
			if r.LocalPort != 0 {
				e = append(e, port(0, r.LocalPort)...)
			}
			if r.RemotePort != 0 {
				e = append(e, port(2, r.RemotePort)...)
			}
			if remote.IsValid() {
				if r.Until.IsZero() {
					e = append(e, address(remote.Addr(), false, remote.Bits())...)
				} else {
					e = append(e, b.lease(remote, r.Until)...)
				}
			}
			if r.Accept {
				e = append(e, &expr.Verdict{Kind: expr.VerdictAccept})
			} else {
				e = append(e, drop(r.Counter)...)
			}
			b.add(r.Name, e...)
		}
	}
}

// lease matches an address until a moment in time. The kernel ends it by two
// clocks: a countdown that nobody can turn back, and the wall clock, which also
// counts the time the computer slept.
func (b *builder) lease(p netip.Prefix, until time.Time) []expr.Any {
	left := until.Sub(b.now)
	if left <= 0 {
		left = time.Millisecond
	}
	kind := nftables.TypeIPAddr
	if p.Addr().Is6() {
		kind = nftables.TypeIP6Addr
	}
	set := &nftables.Set{Table: b.table, Name: fmt.Sprintf("%s%d", setPrefix, b.leases), ID: uint32(b.leases + 1),
		KeyType: kind, HasTimeout: true}
	b.leases++
	if err := b.conn.AddSet(set, []nftables.SetElement{{Key: p.Masked().Addr().AsSlice(), Timeout: left}}); err != nil && b.err == nil {
		b.err = err
	}
	deadline := make([]byte, 8)
	binary.BigEndian.PutUint64(deadline, uint64(until.UnixNano()))
	e := []expr.Any{
		&expr.Meta{Key: metaTimeNS, Register: 1},
		&expr.Byteorder{SourceRegister: 1, DestRegister: 1, Op: expr.ByteorderHton, Len: 8, Size: 8},
		&expr.Cmp{Op: expr.CmpOpLt, Register: 1, Data: deadline},
	}
	load := address(p.Addr(), false, p.Bits())
	return append(append(e, load[:len(load)-1]...), &expr.Lookup{SourceRegister: 1, SetName: set.Name, SetID: set.ID})
}

func ifname(key expr.MetaKey, name string, equal bool) []expr.Any {
	data := make([]byte, unix.IFNAMSIZ)
	copy(data, name)
	op := expr.CmpOpEq
	if !equal {
		op = expr.CmpOpNeq
	}
	return []expr.Any{&expr.Meta{Key: key, Register: 1}, &expr.Cmp{Op: op, Register: 1, Data: data}}
}

func nfproto(v6 bool) []expr.Any {
	p := byte(unix.NFPROTO_IPV4)
	if v6 {
		p = unix.NFPROTO_IPV6
	}
	return []expr.Any{&expr.Meta{Key: expr.MetaKeyNFPROTO, Register: 1}, &expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{p}}}
}

func family(a netip.Addr) []expr.Any { return nfproto(a.Is6()) }

func l4proto(name string) []expr.Any {
	n := map[string]byte{"tcp": unix.IPPROTO_TCP, "udp": unix.IPPROTO_UDP, "icmp": unix.IPPROTO_ICMP, "icmpv6": unix.IPPROTO_ICMPV6}[name]
	return []expr.Any{&expr.Meta{Key: expr.MetaKeyL4PROTO, Register: 1}, &expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{n}}}
}

func port(offset uint32, p uint16) []expr.Any {
	return []expr.Any{
		&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseTransportHeader, Offset: offset, Len: 2},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: binaryutil.BigEndian.PutUint16(p)},
	}
}

func address(a netip.Addr, source bool, bits int) []expr.Any {
	size, off := uint32(4), uint32(16)
	if a.Is6() {
		size, off = 16, 24
	}
	if source {
		off -= size
	}
	raw := a.AsSlice()
	e := []expr.Any{&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseNetworkHeader, Offset: off, Len: size}}
	if bits < int(size)*8 {
		mask := make([]byte, size)
		for i := range mask {
			if n := bits - i*8; n >= 8 {
				mask[i] = 0xff
			} else if n > 0 {
				mask[i] = byte(0xff << (8 - n))
			}
			raw[i] &= mask[i]
		}
		e = append(e, &expr.Bitwise{SourceRegister: 1, DestRegister: 1, Len: size, Mask: mask, Xor: make([]byte, size)})
	}
	return append(e, &expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: raw})
}

func drop(counter string) []expr.Any {
	return []expr.Any{
		&expr.Objref{Type: int(nftables.ObjTypeCounter), Name: counter},
		&expr.Verdict{Kind: expr.VerdictDrop},
	}
}

func readGuard() (liveGuard, error) {
	var live liveGuard
	c, err := nftables.New()
	if err != nil {
		return live, err
	}
	t, err := findTable(c)
	if err != nil || t == nil {
		return live, err
	}
	live.Exists = true
	objs, err := c.GetNamedObjects(t)
	if err != nil {
		return live, err
	}
	for _, o := range objs {
		co, ok := counterOf(o)
		if !ok {
			continue
		}
		switch {
		case strings.HasPrefix(co.Name, ownerPrefix):
			live.Ours, live.Epoch = true, strings.TrimPrefix(co.Name, ownerPrefix)
		case co.Name == policy.CounterGuard:
			live.GuardDrops = co.Packets
		case co.Name == policy.CounterDNS:
			live.DNSDrops = co.Packets
		case co.Name == policy.CounterArrival:
			live.Refused = co.Packets
		}
	}
	if !live.Ours {
		return live, nil
	}

	chains, err := c.ListChainsOfTableFamily(nftables.TableFamilyINet)
	if err != nil {
		return live, err
	}
	ours := slices.DeleteFunc(chains, func(ch *nftables.Chain) bool { return ch.Table == nil || ch.Table.Name != tableName })
	live.Blocks = slices.ContainsFunc(ours, func(ch *nftables.Chain) bool {
		return ch.Name == chainLeaving && ch.Policy != nil && *ch.Policy == nftables.ChainPolicyDrop
	})
	if live.Digest, err = digestOf(ours, func(ch *nftables.Chain) ([]*nftables.Rule, error) { return c.GetRules(t, ch) }); err != nil {
		return live, err
	}

	sets, err := c.GetSets(t)
	if err != nil {
		return live, err
	}
	for _, s := range sets {
		els, err := c.GetSetElements(s)
		if err != nil {
			return live, err
		}
		for _, el := range els {
			sum := sha256.Sum256(append([]byte(s.Name+"/"), el.Key...))
			live.Leases = append(live.Leases, hex.EncodeToString(sum[:8]))
		}
	}
	sort.Strings(live.Leases)
	return live, nil
}

// digestOf covers chains, policies and rules. The kernel gives them back the way
// they were sent, so it is known before what a table will look like.
func digestOf(chains []*nftables.Chain, rulesOf func(*nftables.Chain) ([]*nftables.Rule, error)) (string, error) {
	chains = slices.Clone(chains)
	slices.SortFunc(chains, func(a, b *nftables.Chain) int { return strings.Compare(a.Name, b.Name) })
	h := sha256.New()
	for _, ch := range chains {
		hook, prio, pol := uint32(math.MaxUint32), int32(0), int64(-1)
		if ch.Hooknum != nil {
			hook = uint32(*ch.Hooknum)
		}
		if ch.Priority != nil {
			prio = int32(*ch.Priority)
		}
		if ch.Policy != nil {
			pol = int64(*ch.Policy)
		}
		fmt.Fprintf(h, "chain %s %s %d %d %d\n", ch.Name, ch.Type, hook, prio, pol)
		rules, err := rulesOf(ch)
		if err != nil {
			return "", err
		}
		for _, r := range rules {
			for _, e := range r.Exprs {
				switch x := e.(type) {
				case *expr.Lookup:
					c := *x
					c.SetID = 0 // a number that the kernel gives
					e = &c
				case *expr.Byteorder:
					continue // the library sends it and cannot read it back
				}
				b, err := json.Marshal(e)
				if err != nil {
					return "", err
				}
				fmt.Fprintf(h, " %T %s", e, b)
			}
			fmt.Fprintf(h, " %x\n", r.UserData)
		}
	}
	return hex.EncodeToString(h.Sum(nil)[:16]), nil
}

func findTable(c *nftables.Conn) (*nftables.Table, error) {
	ts, err := c.ListTablesOfFamily(nftables.TableFamilyINet)
	if err != nil {
		return nil, err
	}
	for _, t := range ts {
		if t.Name == tableName {
			return t, nil
		}
	}
	return nil, nil
}

// readDrops is the cheap read used for metrics.
func readDrops() (guard, dns uint64, epoch string, err error) {
	c, err := nftables.New()
	if err != nil {
		return 0, 0, "", err
	}
	objs, err := c.GetNamedObjects(&nftables.Table{Name: tableName, Family: nftables.TableFamilyINet})
	if err != nil {
		return 0, 0, "", err
	}
	for _, o := range objs {
		if co, ok := counterOf(o); ok {
			switch {
			case strings.HasPrefix(co.Name, ownerPrefix):
				epoch = strings.TrimPrefix(co.Name, ownerPrefix)
			case co.Name == policy.CounterGuard:
				guard = co.Packets
			case co.Name == policy.CounterDNS:
				dns = co.Packets
			}
		}
	}
	return guard, dns, epoch, nil
}

func counterOf(o nftables.Obj) (nftables.CounterObj, bool) {
	switch v := o.(type) {
	case *nftables.CounterObj:
		return *v, true
	case *nftables.NamedObj:
		if co, ok := v.Obj.(*expr.Counter); ok {
			return nftables.CounterObj{Name: v.Name, Bytes: co.Bytes, Packets: co.Packets}, true
		}
	}
	return nftables.CounterObj{}, false
}

// dropWaiting discards packets that passed before the guard was loaded and still
// wait for the hardware address of a router. The kernel keeps them in a queue
// behind the last firewall hook and would send them in the open as soon as the
// router answers, which can be seconds later. That is most likely right after
// joining a network, the very moment a tunnel starts.
//
// Only entries without an answer are touched. The kernel asks again when the
// next packet needs the address.
func dropWaiting() error {
	links, err := netlink.LinkList()
	if err != nil {
		return err
	}
	for _, l := range links {
		if isOurs(l) || l.Attrs().Flags&unix.IFF_LOOPBACK != 0 {
			continue
		}
		ns, err := netlink.NeighList(l.Attrs().Index, netlink.FAMILY_ALL)
		if errors.Is(err, unix.ENODEV) {
			continue
		}
		if err != nil {
			return err
		}
		for _, n := range ns {
			if n.State&unix.NUD_INCOMPLETE == 0 {
				continue
			}
			if err := netlink.NeighDel(&n); err != nil && !errors.Is(err, unix.ENOENT) && !errors.Is(err, unix.ENODEV) {
				return err
			}
		}
	}
	return nil
}
