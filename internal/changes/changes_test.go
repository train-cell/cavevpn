package changes_test

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/changes"
	"github.com/train-cell/cavevpn/internal/gatewaystore"
	"github.com/train-cell/cavevpn/internal/nethelper"
	"github.com/train-cell/cavevpn/internal/nethelper/nettest"
	"github.com/train-cell/cavevpn/internal/netstate"
)

var bg = context.Background()

var (
	me    = changes.By{Role: "admin", Login: "lo-1", Fresh: true}
	stale = changes.By{Role: "admin", Login: "lo-1"} // signed in a while ago
)

type rig struct {
	*changes.Service
	h   *nettest.Helper
	t   *testing.T
	dev gatewaystore.Device
}

func setup(t *testing.T) *rig {
	t.Helper()
	h := nettest.StartFor(t)
	if _, err := h.Root.SaveExit(bg, nethelper.ExitSaveArgs{Exit: nettest.Exit("ex-1"), PrivateKey: make([]byte, 32)}); err != nil {
		t.Fatal(err)
	}
	s, err := gatewaystore.Open(bg, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	r := &rig{Service: &changes.Service{Store: s, Helper: h, Host: nettest.Host()}, h: h, t: t}
	r.must(r.Adopt(bg))
	r.must(s.Do(bg, func(tx *gatewaystore.Tx) (err error) {
		if r.dev, err = tx.Invite("Laptop", "home", 100, time.Minute, 0); err != nil {
			return err
		}
		return errors.Join(tx.BindKey(r.dev.ID, nettest.Key(10)), tx.Activate(r.dev.ID))
	}))
	v4, v6, _ := nettest.Host().Device(r.dev.AddressIndex)
	r.must(h.PutPeer(bg, nethelper.PeerArgs{Peer: netstate.Peer{ID: r.dev.ID, PublicKey: nettest.Key(10), Address4: v4.Addr(), Address6: v6.Addr(), GroupID: "home", State: netstate.PeerActive}}))
	return r
}

func (r *rig) must(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) policy() (p netstate.Policy) {
	r.t.Helper()
	r.must(r.Store.Do(bg, func(tx *gatewaystore.Tx) (err error) { p, err = tx.ActivePolicy(); return err }))
	return p
}

func (r *rig) preview(q changes.Request) changes.Preview {
	r.t.Helper()
	p, err := r.Preview(bg, me, r.policy().Revision, q)
	r.must(err)
	return p
}

// run takes a request through all steps.
func (r *rig) run(q changes.Request) changes.State {
	r.t.Helper()
	p := r.preview(q)
	st, err := r.Apply(bg, me, p.ChangeID)
	r.must(err)
	if st.Stage == gatewaystore.Waiting {
		st, err = r.Confirm(bg, p.ChangeID, time.Now().Add(time.Second))
		r.must(err)
	}
	if st.Stage != gatewaystore.Confirmed {
		r.t.Fatalf("%+v", st)
	}
	return st
}

// throughTheExit previews a change that has to be confirmed.
func (r *rig) throughTheExit() changes.Preview {
	r.t.Helper()
	p := r.preview(changes.Request{Kind: "profile.update", ProfileID: r.policy().Profiles[0].ID, Mode: netstate.ModeExit, ExitID: "ex-1"})
	if !p.NeedsConfirmation {
		r.t.Fatal("this change needs no confirmation")
	}
	return p
}

func code(t *testing.T, err error, want, detail string) {
	t.Helper()
	if err == nil || nethelper.Code(err) != want || nethelper.Detail(err) != detail {
		t.Fatalf("got %v, want %s %s", err, want, detail)
	}
}

func (r *rig) away() string {
	r.run(changes.Request{Kind: "profile.create", Name: "Away", Mode: netstate.ModeExit, ExitID: "ex-1", Filters: &[]string{"ads", "malware"}})
	p := r.policy()
	return p.Profiles[len(p.Profiles)-1].ID
}

// late is a helper whose answers arrive after something else has happened.
type late struct {
	changes.Helper
	afterHello, afterStatus, beforeApply func()
}

func once(f *func()) {
	if g := *f; g != nil {
		*f = nil
		g()
	}
}

func (l *late) Hello(ctx context.Context) (nethelper.Hello, error) {
	h, err := l.Helper.Hello(ctx)
	once(&l.afterHello)
	return h, err
}

func (l *late) Status(ctx context.Context) (nethelper.Status, error) {
	st, err := l.Helper.Status(ctx)
	once(&l.afterStatus)
	return st, err
}

func (l *late) Apply(ctx context.Context, a nethelper.ApplyArgs) (nethelper.ApplyResult, error) {
	once(&l.beforeApply)
	return l.Helper.Apply(ctx, a)
}

// The version in force is asked for after every event, also while somebody
// confirms a change. An answer from before that must not bring the old version
// back: every later change would be refused as outdated, and loading the page
// again would not help.
func TestAnOldAnswerDoesNotBringTheOldVersionBack(t *testing.T) {
	for _, after := range []string{"status", "version"} {
		t.Run("confirmed after the "+after, func(t *testing.T) {
			r := setup(t)
			p := r.throughTheExit()
			_, err := r.Apply(bg, me, p.ChangeID)
			r.must(err)
			confirmed := make(chan error, 1)
			confirm := func() {
				go func() {
					_, err := r.Confirm(bg, p.ChangeID, time.Now().Add(time.Second))
					confirmed <- err
				}()
				select { // it may have to wait for the one who asked
				case err := <-confirmed:
					confirmed <- err
				case <-time.After(time.Second):
				}
			}
			l := &late{Helper: r.h}
			if after == "status" {
				l.afterStatus = confirm
			} else {
				l.afterHello = confirm
			}
			r.Helper = l
			r.must(r.Adopt(bg))
			r.must(<-confirmed)
			h, err := r.h.Hello(bg)
			r.must(err)
			if got := r.policy().Revision; got != h.Policy.Revision {
				t.Fatalf("version %d is in force and %d is recorded", h.Policy.Revision, got)
			}
			r.run(changes.Request{Kind: "block.add", Domain: "x.example.com"})
		})
	}
}

// A change that begins while the helper is asked is unknown to its answer. It
// still goes on.
func TestAnOldAnswerDoesNotEndANewChange(t *testing.T) {
	waits := func(r *rig, id string) {
		r.t.Helper()
		st, err := r.Get(bg, id)
		r.must(err)
		if st.Stage != gatewaystore.Waiting {
			r.t.Fatalf("%+v", st)
		}
		_, err = r.Confirm(bg, id, time.Now().Add(time.Second))
		r.must(err)
	}
	t.Run("begun after the answer", func(t *testing.T) {
		r := setup(t)
		p := r.throughTheExit()
		r.Helper = &late{Helper: r.h, afterStatus: func() {
			_, err := r.Apply(bg, me, p.ChangeID)
			r.must(err)
		}}
		r.must(r.Adopt(bg))
		waits(r, p.ChangeID)
	})
	t.Run("on its way to the helper", func(t *testing.T) {
		r := setup(t)
		p := r.throughTheExit()
		asked, applied, adopted := make(chan struct{}), make(chan struct{}), make(chan error, 1)
		r.Helper = &late{Helper: r.h,
			beforeApply: func() {
				go func() { adopted <- r.Adopt(bg) }()
				<-asked
			},
			afterStatus: func() { close(asked); <-applied },
		}
		_, err := r.Apply(bg, me, p.ChangeID)
		r.must(err)
		close(applied)
		r.must(<-adopted)
		waits(r, p.ChangeID)
	})
}

// A device that leaves a group behind an exit shows the house again. That is
// the same loss as moving the whole group, so it needs the same warning.
func TestMovingADeviceIsShown(t *testing.T) {
	r := setup(t)
	away := r.away()
	p := r.preview(changes.Request{Kind: "group.create", Name: "Travel", ProfileID: away})
	if len(p.Lines) != 2 || !strings.HasSuffix(p.Lines[0].Path, "/name") || p.Lines[0].Before != nil || *p.Lines[0].After != "Travel" {
		t.Fatalf("the name of a new group is missing: %+v", p.Lines)
	}
	r.run(changes.Request{Kind: "group.create", Name: "Travel", ProfileID: away})
	groups := r.policy().Groups
	travel := groups[len(groups)-1].ID

	move := func(to string) changes.Preview {
		return r.preview(changes.Request{Kind: "device.group", DeviceID: r.dev.ID, GroupID: to})
	}
	p = move(travel)
	if len(p.Lines) != 1 || p.Lines[0].Path != "devices/"+r.dev.ID+"/group" || *p.Lines[0].Before != "home" || *p.Lines[0].After != travel || p.Critical() || !slices.Contains(p.Warnings, "offline-when-exit-is-down") {
		t.Fatalf("%+v", p)
	}
	r.run(changes.Request{Kind: "device.group", DeviceID: r.dev.ID, GroupID: travel})
	p = move("home")
	if !p.Critical() || !slices.Contains(p.Warnings, "home-address-becomes-visible") || !slices.Contains(p.Warnings, "open-connections-end") {
		t.Fatalf("the way back to the house is not marked: %+v", p)
	}
	p = r.preview(changes.Request{Kind: "profile.update", ProfileID: away, Name: "Abroad"})
	if len(p.Lines) != 1 || *p.Lines[0].Before != "Away" || *p.Lines[0].After != "Abroad" || p.NeedsConfirmation {
		t.Fatalf("%+v", p)
	}
}

func TestProfileChangeFromPreviewToConfirmation(t *testing.T) {
	r := setup(t)
	away := r.away()
	p := r.preview(changes.Request{Kind: "group.profile", GroupID: "home", ProfileID: away})
	if p.AffectedDevices != 1 || len(p.Affected) != 1 || !p.NeedsConfirmation || p.Critical() || len(p.Lines) != 1 || *p.Lines[0].Before != "home" || *p.Lines[0].After != away {
		t.Fatalf("%+v", p)
	}
	for _, w := range []string{"offline-when-exit-is-down", "open-connections-end", "returns-by-itself-without-confirmation"} {
		if !slices.Contains(p.Warnings, w) {
			t.Errorf("no warning %s in %v", w, p.Warnings)
		}
	}
	if r.h.Kernel.Path(r.dev.ID) != "HOME_GATEWAY" {
		t.Fatal("a preview changed the machine")
	}
	opened := time.Now()
	st, err := r.Apply(bg, stale, p.ChangeID)
	r.must(err)
	if st.Stage != gatewaystore.Waiting || st.RemainingMs <= 0 || st.RemainingMs > 60000 {
		t.Fatalf("%+v", st)
	}
	_, err = r.Apply(bg, stale, p.ChangeID)
	code(t, err, "CONFLICT", "change-used")
	_, err = r.Confirm(bg, p.ChangeID, opened)
	code(t, err, "CONFLICT", "same-connection")
	st, err = r.Confirm(bg, p.ChangeID, time.Now().Add(time.Second))
	r.must(err)
	if st.Stage != gatewaystore.Confirmed || r.h.Kernel.Path(r.dev.ID) != "GATEWAY_EXIT" {
		t.Fatalf("%+v", st)
	}
	hello, err := r.h.Hello(bg)
	r.must(err)
	if hello.Policy.Revision != r.policy().Revision {
		t.Fatal("two versions of the truth")
	}
	// The way back hides less, so it asks for the password.
	back := r.preview(changes.Request{Kind: "group.profile", GroupID: "home", ProfileID: "home"})
	if !back.Critical() || !slices.Contains(back.Warnings, "home-address-becomes-visible") {
		t.Fatalf("%+v", back)
	}
	_, err = r.Apply(bg, stale, back.ChangeID)
	code(t, err, "PERMISSION_DENIED", "password-again")
}

func TestTwoAdministratorsOneWins(t *testing.T) {
	r := setup(t)
	base := r.policy().Revision
	a, err := r.Preview(bg, me, base, changes.Request{Kind: "block.add", Domain: "one.example.com"})
	r.must(err)
	b, err := r.Preview(bg, me, base, changes.Request{Kind: "block.add", Domain: "two.example.com"})
	r.must(err)
	_, err = r.Apply(bg, me, a.ChangeID)
	r.must(err)
	_, err = r.Apply(bg, me, b.ChangeID)
	code(t, err, "STALE_REVISION", "")
	_, err = r.Preview(bg, me, base, changes.Request{Kind: "block.add", Domain: "two.example.com"})
	code(t, err, "STALE_REVISION", "")
	if got := r.policy().Blocked; !slices.Equal(got, []string{"one.example.com"}) {
		t.Fatal(got)
	}
}

func TestSecondChangeWaits(t *testing.T) {
	r := setup(t)
	away := r.away()
	p := r.preview(changes.Request{Kind: "group.profile", GroupID: "home", ProfileID: away})
	q := r.preview(changes.Request{Kind: "block.add", Domain: "x.example.com"})
	_, err := r.Apply(bg, me, p.ChangeID)
	r.must(err)
	_, err = r.Apply(bg, me, q.ChangeID)
	code(t, err, "BUSY", "change-waiting")
}

func TestFailureIsShownWithItsReason(t *testing.T) {
	r := setup(t)
	away := r.away()
	before := r.policy()
	r.h.Kernel.Fail("paths", true)
	p := r.preview(changes.Request{Kind: "group.profile", GroupID: "home", ProfileID: away})
	_, err := r.Apply(bg, me, p.ChangeID)
	code(t, err, "INTERNAL", "paths")
	st, err := r.Get(bg, p.ChangeID)
	r.must(err)
	if st.Stage != gatewaystore.Failed || st.Reason != "INTERNAL" {
		t.Fatalf("%+v", st)
	}
	after := r.policy()
	if after.Groups[0].ProfileID != before.Groups[0].ProfileID || after.Revision <= before.Revision {
		t.Fatalf("%d -> %d", before.Revision, after.Revision)
	}
}

func TestTheHelperDecidesHowAChangeEnded(t *testing.T) {
	r := setup(t)
	away := r.away()
	p := r.preview(changes.Request{Kind: "group.profile", GroupID: "home", ProfileID: away})
	_, err := r.Apply(bg, me, p.ChangeID)
	r.must(err)
	// The daemon was away while the helper went back.
	_, err = r.h.Rollback(bg, p.ChangeID)
	r.must(err)
	r.must(r.Adopt(bg))
	st, err := r.Get(bg, p.ChangeID)
	r.must(err)
	if st.Stage != gatewaystore.RolledBack || r.policy().Groups[0].ProfileID != "home" {
		t.Fatalf("%+v", st)
	}
	_, err = r.Confirm(bg, p.ChangeID, time.Now().Add(time.Second))
	code(t, err, "CONFLICT", "change-over")
	hello, _ := r.h.Hello(bg)
	if hello.Policy.Revision != r.policy().Revision {
		t.Fatal("two versions of the truth")
	}
}

func TestGroupsFollowTheirDevices(t *testing.T) {
	r := setup(t)
	r.run(changes.Request{Kind: "group.create", Name: "Τηλεόραση", ProfileID: "home"})
	p := r.policy()
	tv := p.Groups[len(p.Groups)-1].ID
	st := r.run(changes.Request{Kind: "device.group", DeviceID: r.dev.ID, GroupID: tv})
	if st.Preview.NeedsConfirmation {
		t.Error("both groups follow the same profile, nothing can break")
	}
	_, err := r.Preview(bg, me, r.policy().Revision, changes.Request{Kind: "group.delete", GroupID: tv})
	code(t, err, "CONFLICT", "group-has-devices")
	r.must(r.Store.Do(bg, func(tx *gatewaystore.Tx) error {
		d, err := tx.Device(r.dev.ID)
		if d.GroupID != tv {
			t.Errorf("the list shows %s", d.GroupID)
		}
		g, _ := tx.Groups()
		if g[1].Name != "Τηλεόραση" {
			t.Errorf("%+v", g)
		}
		return err
	}))
	r.run(changes.Request{Kind: "group.delete", GroupID: "home"})
}

func TestLocalAccessIsNarrow(t *testing.T) {
	r := setup(t)
	ask := func(dest string) error {
		_, err := r.Preview(bg, me, r.policy().Revision, changes.Request{Kind: "rule.add", GroupID: "home", Destination: dest, Service: &netstate.Port{Protocol: "tcp", Port: 8009}, Reason: "Casting", Minutes: 60})
		return err
	}
	for _, bad := range []string{"8.8.8.8", "192.168.1.0/24", "0.0.0.0", "10.83.100.1", "router.lan", "fe80::1%eth0", "::ffff:192.168.1.4"} {
		code(t, ask(bad), "INVALID_REQUEST", "destination")
	}
	r.must(ask("192.168.1.40"))
	r.run(changes.Request{Kind: "rule.add", GroupID: "home", Destination: "192.168.1.40", Service: &netstate.Port{Protocol: "tcp", Port: 8009}, Reason: "Casting", Permanent: true})
	_, err := r.Preview(bg, me, r.policy().Revision, changes.Request{Kind: "group.profile", GroupID: "home", ProfileID: r.away()})
	if nethelper.Code(err) == "STALE_REVISION" { // away() made a new version
		p := r.policy()
		_, err = r.Preview(bg, me, p.Revision, changes.Request{Kind: "group.profile", GroupID: "home", ProfileID: p.Profiles[1].ID})
	}
	code(t, err, "CONFLICT", "local-access-needs-home-profile")
}

// What is opened has an end, or somebody said that it has none. Either way the
// preview tells it before anything changes.
func TestWhatIsOpenedHasAnEndThatSomebodySaw(t *testing.T) {
	r := setup(t)
	rule := func(minutes int, permanent bool) (changes.Preview, error) {
		return r.Preview(bg, me, r.policy().Revision, changes.Request{Kind: "rule.add", GroupID: "home", Destination: "192.168.1.40", Service: &netstate.Port{Protocol: "tcp", Port: 8009}, Reason: "Casting", Minutes: minutes, Permanent: permanent})
	}
	for _, bad := range []struct {
		minutes   int
		permanent bool
	}{{0, false}, {60, true}, {-1, true}} {
		_, err := rule(bad.minutes, bad.permanent)
		code(t, err, "INVALID_REQUEST", "minutes")
	}
	const forEver = "rule-stays-until-you-end-it"
	after := func(p changes.Preview, err error) string {
		t.Helper()
		r.must(err)
		return *p.Lines[0].After
	}
	in := func(p changes.Preview, minutes int) string {
		return p.ExpiresAt.Add(time.Duration(minutes)*time.Minute - changes.PreviewLife).UTC().Format(time.RFC3339)
	}
	p, err := rule(60, false)
	if got := after(p, err); got != "home 192.168.1.40 tcp/8009 "+in(p, 60) || slices.Contains(p.Warnings, forEver) {
		t.Errorf("%q %v", got, p.Warnings)
	}
	p, err = rule(0, true)
	if got := after(p, err); got != "home 192.168.1.40 tcp/8009 open-ended" || !slices.Contains(p.Warnings, forEver) {
		t.Errorf("%q %v", got, p.Warnings)
	}
	p, err = r.Preview(bg, me, r.policy().Revision, changes.Request{Kind: "exception.add", Domain: "shop.example.com", Category: "ads", Minutes: 30})
	if got := after(p, err); got != "ads shop.example.com "+in(p, 30) {
		t.Errorf("%q", got)
	}
}

func TestOnlyTheFieldsOfAKindAreAccepted(t *testing.T) {
	r := setup(t)
	yes := true
	for name, q := range map[string]changes.Request{
		"unknown kind":      {Kind: "shell"},
		"extra field":       {Kind: "block.add", Domain: "a.example.com", Combined: &yes},
		"missing field":     {Kind: "exception.add", Domain: "a.example.com", Category: "ads"},
		"malware exception": {Kind: "exception.add", Domain: "a.example.com", Category: "malware", Minutes: 5},
		"open exception":    {Kind: "exception.add", Domain: "a.example.com", Category: "ads", Minutes: 5, Permanent: true},
		"endless exception": {Kind: "exception.add", Domain: "a.example.com", Category: "ads", Minutes: 1 << 30},
		"terminal control":  {Kind: "group.create", Name: "a\x1b[0m", ProfileID: "home"},
		"line in a name":    {Kind: "block.add", Domain: "a.example.com\nlocal-zone: x"},
	} {
		if _, err := r.Preview(bg, me, r.policy().Revision, q); nethelper.Code(err) != "INVALID_REQUEST" {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestCombinedProtectionAsksForEverything(t *testing.T) {
	r := setup(t)
	yes := true
	_, err := r.Preview(bg, me, r.policy().Revision, changes.Request{Kind: "profile.create", Name: "All", Mode: netstate.ModeExit, ExitID: "ex-1", Filters: &[]string{"ads"}, Combined: &yes})
	if nethelper.Code(err) != "INVALID_REQUEST" {
		t.Fatalf("%v", err)
	}
	r.run(changes.Request{Kind: "profile.create", Name: "All", Mode: netstate.ModeExit, ExitID: "ex-1", Filters: &netstate.Categories, Combined: &yes})
}

func TestEveryKindOfTheListWorks(t *testing.T) {
	r := setup(t)
	url, none := "https://address.example/ip", ""
	r.run(changes.Request{Kind: "exception.add", Domain: "Shop.Example.com.", Category: "ads", Minutes: 30})
	p := r.policy()
	if p.Exceptions[0].Domain != "shop.example.com" {
		t.Fatal(p.Exceptions)
	}
	r.run(changes.Request{Kind: "exception.remove", ExceptionID: p.Exceptions[0].ID})
	r.run(changes.Request{Kind: "block.add", Domain: "παράδειγμα.example.com"})
	if got := r.policy().Blocked[0]; !strings.HasPrefix(got, "xn--") {
		t.Fatal(got)
	}
	r.run(changes.Request{Kind: "block.remove", Domain: "παράδειγμα.example.com"})
	r.run(changes.Request{Kind: "rule.add", GroupID: "home", Destination: "192.168.1.40", Service: &netstate.Port{Protocol: "tcp", Port: 8009}, Reason: "Casting", Minutes: 60})
	r.run(changes.Request{Kind: "rule.remove", RuleID: r.policy().Rules[0].ID})
	r.run(changes.Request{Kind: "resolver.set", ResolverID: "mullvad-dns"})
	r.run(changes.Request{Kind: "resolver.set", ResolverID: "quad9-secured"})
	if r.policy().Upstream != nil {
		t.Fatal("the default resolver is stored as a change")
	}
	r.run(changes.Request{Kind: "verifier.set", URL: &url})
	r.run(changes.Request{Kind: "verifier.set", URL: &none})
	r.run(changes.Request{Kind: "profile.update", ProfileID: "home", Filters: &[]string{"malware"}, Name: "Σπίτι"})
	away := r.away()
	r.run(changes.Request{Kind: "profile.delete", ProfileID: away})
	_, err := r.Preview(bg, me, r.policy().Revision, changes.Request{Kind: "profile.delete", ProfileID: "home"})
	code(t, err, "CONFLICT", "profile-in-use")
}

func TestAnotherSignInNeedsItsOwnPreview(t *testing.T) {
	r := setup(t)
	p := r.preview(changes.Request{Kind: "block.add", Domain: "x.example.com"})
	_, err := r.Apply(bg, changes.By{Role: "admin", Login: "lo-2", Fresh: true}, p.ChangeID)
	code(t, err, "CONFLICT", "preview-expired")
	if len(r.policy().Blocked) != 0 {
		t.Fatal("applied")
	}
}

func TestRestoredPolicyBecomesStricterNotWeaker(t *testing.T) {
	r := setup(t)
	yes := true
	r.run(changes.Request{Kind: "profile.create", Name: "All", Mode: netstate.ModeExit, ExitID: "ex-1", Filters: &netstate.Categories, Combined: &yes})
	r.run(changes.Request{Kind: "group.profile", GroupID: "home", ProfileID: r.policy().Profiles[1].ID})
	old := r.policy()
	r.run(changes.Request{Kind: "group.profile", GroupID: "home", ProfileID: "home"})
	old.Profiles[1].ExitID = "ex-gone"
	old.Rules = []netstate.Rule{{ID: "ru-1", GroupID: "home", Destination: netip.MustParseAddr("8.8.8.8"), Service: netstate.Port{Protocol: "tcp", Port: 80}, Reason: "x"}}
	p, err := r.Replace(bg, me, old)
	r.must(err)
	for _, w := range []string{"exit-missing", "rule-for-another-network"} {
		if !slices.Contains(p.Warnings, w) {
			t.Errorf("no %s in %v", w, p.Warnings)
		}
	}
	_, err = r.Apply(bg, me, p.ChangeID)
	r.must(err)
	_, err = r.Confirm(bg, p.ChangeID, time.Now().Add(time.Second))
	r.must(err)
	if got := r.h.Kernel.Path(r.dev.ID); got != "DNS_ONLY" {
		t.Fatalf("the device uses %s", got)
	}
}
