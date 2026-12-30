package api

import (
	"errors"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/train-cell/cavevpn/internal/changes"
	"github.com/train-cell/cavevpn/internal/enrollment"
	"github.com/train-cell/cavevpn/internal/gatewayhost"
	"github.com/train-cell/cavevpn/internal/gatewaymetrics"
	"github.com/train-cell/cavevpn/internal/gatewaystore"
	"github.com/train-cell/cavevpn/internal/invite"
	"github.com/train-cell/cavevpn/internal/nethelper"
	"github.com/train-cell/cavevpn/internal/netstate"
)

// table lists every route of the management interface. There is no other one.
func (s *Server) table() []route {
	return []route{
		{"GET /v1/identity", open, reads, s.identity},
		{"POST /v1/setup", open, plain, s.setup("setup")},
		{"POST /v1/recovery", open, plain, s.setup("recovery")},
		{"POST /v1/session", open, plain, s.signIn},
		{"GET /v1/session", signed, reads, s.readSession},
		{"DELETE /v1/session", signed, plain, s.signOut},
		{"POST /v1/session/password", signed, plain, s.again},
		{"PUT /v1/session/password", signed, plain, s.changePassword},

		{"GET /v1/status", signed, reads, s.status},
		{"GET /v1/capabilities", signed, reads, s.capabilities},
		{"GET /v1/events", signed, waits, s.stream},
		{"GET /v1/events/next", signed, waits, s.next},

		{"GET /v1/devices", signed, reads, s.devices},
		{"PUT /v1/devices/{id}", signed, writes, s.renameDevice},
		{"DELETE /v1/devices/{id}", signed, writes, s.forgetDevice},
		{"POST /v1/devices/{id}/rotate-key", recent, writes, s.rotateKey},
		{"POST /v1/devices/{id}/revoke", recent, writes, s.revokeDevice},
		{"POST /v1/enrollments", recent, writes, s.invite},
		{"GET /v1/enrollments/{id}", signed, reads, s.enrollment},
		{"POST /v1/enrollments/{id}/confirm", signed, writes, s.confirmDevice},
		{"DELETE /v1/enrollments/{id}", signed, writes, s.cancelDevice},

		{"GET /v1/groups", signed, reads, s.groups},
		{"PUT /v1/groups/{id}", signed, writes, s.renameGroup},
		{"POST /v1/groups/{id}/reopen", recent, writes, s.reopenGroup},
		{"GET /v1/profiles", signed, reads, s.profiles},
		{"POST /v1/profiles/{id}/check", signed, plain, s.checkProfile},
		{"GET /v1/exits", signed, reads, s.exits},
		{"GET /v1/policy", signed, reads, s.policy},
		{"GET /v1/filters", signed, reads, s.filters},
		{"POST /v1/filters/explain", signed, plain, s.explain},
		{"GET /v1/resolvers", signed, reads, s.resolvers},

		{"POST /v1/changes/preview", signed, plain, s.preview},
		{"GET /v1/changes/current", signed, reads, s.currentChange},
		{"GET /v1/changes/{id}", signed, reads, s.change},
		{"POST /v1/changes/{id}/apply", signed, writes, s.apply},
		{"POST /v1/changes/{id}/confirm", signed, writes, s.confirm},
		{"POST /v1/changes/{id}/rollback", signed, writes, s.rollback},

		{"GET /v1/metrics/summary", signed, reads, s.summary},
		{"DELETE /v1/metrics/history", signed, plain, s.clearHistory},
		{"GET /v1/audit", signed, reads, s.audit},
		{"DELETE /v1/audit", recent, plain, s.clearAudit},
		{"GET /v1/settings", signed, reads, s.settings},
		{"PUT /v1/settings", recent, writes, s.saveSettings},
		{"POST /v1/backups", recent, plain, s.backup},

		{"POST /v1/console/code", root, plain, s.issue},
		{"POST /v1/console/restore/check", root, plain, s.checkBackup},
		{"POST /v1/console/restore", root, plain, s.restore},
	}
}

func (s *Server) by(c *call) changes.By {
	return changes.By{Role: c.role, Login: c.login, Fresh: c.fresh}
}

func (s *Server) audited(c *call, kind string) error {
	return s.Store.Do(c.Context(), func(t *gatewaystore.Tx) error {
		return t.Audit(gatewaystore.Event{Type: kind, Role: c.role, Result: "ok"})
	})
}

func missing(err error, what string) error {
	switch {
	case errors.Is(err, gatewaystore.ErrNoPolicy):
		return errNoPolicy
	case errors.Is(err, gatewaystore.ErrNotFound):
		return refuse("NOT_FOUND", what)
	case errors.Is(err, gatewaystore.ErrConflict):
		return refuse("CONFLICT", what)
	}
	return err
}

// identity is what somebody may know before signing in: which gateway this is
// and whether it still waits for its first setup.
func (s *Server) identity(c *call) (any, error) {
	who := s.Devices.Who()
	state := "ready"
	if err := s.Store.Do(c.Context(), func(t *gatewaystore.Tx) error {
		_, err := t.Admin()
		if errors.Is(err, gatewaystore.ErrNotFound) {
			state = "setup"
			return nil
		}
		return err
	}); err != nil {
		return nil, err
	}
	return map[string]any{"schemaVersion": 1, "gatewayId": who.GatewayID, "label": who.Label, "code": who.Code(), "state": state}, nil
}

// one returns a device after a change, read back like in the list.
func (s *Server) one(c *call, id string) (any, error) {
	p, err := s.look(c)
	if err != nil {
		return nil, err
	}
	for _, d := range p.devices {
		if d.ID == id {
			return s.deviceView(p, d), nil
		}
	}
	return nil, refuse("NOT_FOUND", "device")
}

func (c *call) name() (string, error) {
	var q struct {
		Name string `json:"name"`
	}
	if err := c.into(&q); err != nil {
		return "", err
	}
	if !invite.ValidName(q.Name) {
		return "", refuse("INVALID_REQUEST", "name")
	}
	return q.Name, nil
}

func (s *Server) renameDevice(c *call) (any, error) {
	name, err := c.name()
	if err != nil {
		return nil, err
	}
	id := c.PathValue("id")
	if err := s.Store.Do(c.Context(), func(t *gatewaystore.Tx) error { return t.Rename(id, name) }); err != nil {
		return nil, missing(err, "device")
	}
	s.Events.Publish(TopicDevices)
	return s.one(c, id)
}

func (s *Server) forgetDevice(c *call) (any, error) {
	if err := s.Store.Do(c.Context(), func(t *gatewaystore.Tx) error {
		if _, err := t.Device(c.PathValue("id")); err != nil {
			return missing(err, "device")
		}
		return t.Forget(c.PathValue("id"))
	}); err != nil {
		return nil, missing(err, "device-in-use")
	}
	s.Events.Publish(TopicDevices)
	return struct{}{}, nil
}

type keyBody struct {
	PublicKey   string `json:"publicKey"`
	Fingerprint string `json:"fingerprint"`
}

func (s *Server) rotateKey(c *call) (any, error) {
	var q keyBody
	if err := c.into(&q); err != nil {
		return nil, err
	}
	d, err := s.Devices.Rotate(c.Context(), c.PathValue("id"), q.PublicKey, q.Fingerprint)
	if err != nil {
		return nil, err
	}
	if err := s.audited(c, "device.key"); err != nil {
		return nil, err
	}
	return s.one(c, d.ID)
}

func (s *Server) revokeDevice(c *call) (any, error) {
	id := c.PathValue("id")
	err := s.Devices.Revoke(c.Context(), id)
	result := "ok"
	if err != nil {
		result = nethelper.Code(err)
	}
	if e := s.Store.Do(c.Context(), func(t *gatewaystore.Tx) error {
		return t.Audit(gatewaystore.Event{Type: "device.revoked", Role: c.role, Result: result})
	}); err == nil {
		err = e
	}
	if err != nil {
		return nil, err
	}
	return s.one(c, id)
}

// EnrollmentView is an open invitation.
type EnrollmentView struct {
	Device DeviceView `json:"device"`
	// Invite holds public data only. Reading it is not enough to join.
	Invite      string `json:"invite"`
	GatewayCode string `json:"gatewayCode"`
}

func (s *Server) invite(c *call) (any, error) {
	var q enrollment.Wish
	if err := c.into(&q); err != nil {
		return nil, err
	}
	d, text, err := s.Devices.Invite(c.Context(), q)
	if err != nil {
		return nil, err
	}
	if err := s.audited(c, "device.invited"); err != nil {
		return nil, err
	}
	c.status = http.StatusCreated
	return EnrollmentView{Device: s.deviceView(picture{}, d), Invite: text, GatewayCode: s.Devices.Who().Code()}, nil
}

func (s *Server) enrollment(c *call) (any, error) {
	text, err := s.Devices.Text(c.Context(), c.PathValue("id"))
	if err != nil {
		return nil, err
	}
	v, err := s.one(c, c.PathValue("id"))
	if err != nil {
		return nil, err
	}
	return EnrollmentView{Device: v.(DeviceView), Invite: text, GatewayCode: s.Devices.Who().Code()}, nil
}

func (s *Server) confirmDevice(c *call) (any, error) {
	var q keyBody
	if err := c.into(&q); err != nil {
		return nil, err
	}
	d, err := s.Devices.Confirm(c.Context(), c.PathValue("id"), q.PublicKey, q.Fingerprint)
	if err != nil {
		return nil, err
	}
	if err := s.audited(c, "device.approved"); err != nil {
		return nil, err
	}
	return s.one(c, d.ID)
}

func (s *Server) cancelDevice(c *call) (any, error) {
	return struct{}{}, s.Devices.Cancel(c.Context(), c.PathValue("id"))
}

func (s *Server) renameGroup(c *call) (any, error) {
	name, err := c.name()
	if err != nil {
		return nil, err
	}
	id := c.PathValue("id")
	if err := s.Store.Do(c.Context(), func(t *gatewaystore.Tx) error {
		p, err := t.ActivePolicy()
		if err != nil {
			return err
		}
		if p.GroupByID(id) == nil {
			return refuse("NOT_FOUND", "group")
		}
		return t.PutGroup(id, name)
	}); err != nil {
		return nil, missing(err, "group")
	}
	s.Events.Publish(TopicPolicy)
	p, err := s.look(c)
	if err != nil {
		return nil, err
	}
	for _, g := range p.groupViews() {
		if g.ID == id {
			return g, nil
		}
	}
	return nil, refuse("NOT_FOUND", "group")
}

func (s *Server) reopenGroup(c *call) (any, error) {
	return struct{}{}, s.Changes.Reopen(c.Context(), c.PathValue("id"), c.role)
}

// checkProfile looks right now instead of waiting for the next turn.
func (s *Server) checkProfile(c *call) (any, error) {
	id := c.PathValue("id")
	if _, err := s.Helper.Probe(c.Context(), id); err != nil {
		return nil, err
	}
	p, err := s.look(c)
	if err != nil {
		return nil, err
	}
	if x := p.policy.ProfileByID(id); x != nil && x.Mode == netstate.ModeExit && p.policy.Verifier != "" {
		// An unreachable service is part of the result, not a failure of the check.
		if _, err := s.Helper.CheckAddress(c.Context(), id); err != nil && nethelper.Code(err) != "VERIFIER_UNREACHABLE" {
			return nil, err
		}
		if p, err = s.look(c); err != nil {
			return nil, err
		}
	}
	for _, v := range p.profileViews() {
		if v.ID == id {
			return v, nil
		}
	}
	return nil, refuse("NOT_FOUND", "profile")
}

func (s *Server) resolvers(*call) (any, error) {
	type view struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		TLSName string `json:"tlsName"`
		Policy  string `json:"policy"`
	}
	out := []view{}
	known := false
	for _, r := range gatewayhost.Resolvers {
		out = append(out, view{r.ProviderID, r.Name, r.TLSName, r.Policy})
		known = known || r.ProviderID == s.Host.Upstream.ProviderID
	}
	if u := s.Host.Upstream; !known { // chosen by the owner in the host file
		out = append(out, view{u.ProviderID, u.ProviderID, u.TLSName, ""})
	}
	return map[string]any{"resolvers": out}, nil
}

func (s *Server) preview(c *call) (any, error) {
	base, err := c.revision()
	if err != nil {
		return nil, err
	}
	var q changes.Request
	if err := c.into(&q); err != nil {
		return nil, err
	}
	c.status = http.StatusCreated
	return s.Changes.Preview(c.Context(), s.by(c), base, q)
}

func (s *Server) currentChange(c *call) (any, error) {
	st, err := s.Changes.Current(c.Context())
	return map[string]any{"change": st}, err
}

func (s *Server) change(c *call) (any, error) {
	return s.Changes.Get(c.Context(), c.PathValue("id"))
}

func (s *Server) apply(c *call) (any, error) {
	st, err := s.Changes.Apply(c.Context(), s.by(c), c.PathValue("id"))
	if err == nil && st.Stage == gatewaystore.Waiting {
		c.w.Header().Set("Connection", "close")
		s.renew()
	}
	return st, err
}

func (s *Server) confirm(c *call) (any, error) {
	st, err := s.Changes.Confirm(c.Context(), c.PathValue("id"), c.opened())
	if nethelper.Detail(err) == "same-connection" {
		c.w.Header().Set("Connection", "close") // the next try comes on a new one
	}
	return st, err
}

func (s *Server) rollback(c *call) (any, error) {
	return s.Changes.Rollback(c.Context(), c.PathValue("id"))
}

func (s *Server) summary(c *call) (any, error) {
	w := c.URL.Query().Get("window")
	if w == "" {
		w = "session"
	}
	if w != "session" && w != "24h" && w != "7d" {
		return nil, refuse("INVALID_REQUEST", "window")
	}
	out, err := s.Metrics.Summary(c.Context(), w)
	if errors.Is(err, gatewaymetrics.ErrOff) {
		return nil, refuse("CONFLICT", "history-off")
	}
	return out, err
}

func (s *Server) clearHistory(c *call) (any, error) {
	if err := s.Metrics.Clear(); err != nil {
		return nil, err
	}
	s.Events.Publish(TopicSettings)
	return struct{}{}, s.audited(c, "history.deleted")
}

func (s *Server) audit(c *call) (any, error) {
	before := int64(0)
	if q := c.URL.Query().Get("before"); q != "" {
		n, err := strconv.ParseInt(q, 10, 64)
		if err != nil || n < 1 {
			return nil, refuse("INVALID_REQUEST", "before")
		}
		before = n
	}
	var list []gatewaystore.Event
	var next int64
	if err := s.Store.Do(c.Context(), func(t *gatewaystore.Tx) (err error) { list, next, err = t.AuditPage(before, 50); return err }); err != nil {
		return nil, err
	}
	out := map[string]any{"events": list, "next": nil, "keptDays": int(gatewaystore.AuditKeep / (24 * time.Hour))}
	if next > 0 {
		out["next"] = strconv.FormatInt(next, 10)
	}
	return out, nil
}

func (s *Server) clearAudit(c *call) (any, error) {
	return struct{}{}, s.Store.Do(c.Context(), func(t *gatewaystore.Tx) error {
		if err := t.ClearAudit(); err != nil {
			return err
		}
		return t.Audit(gatewaystore.Event{Type: "audit.deleted", Role: c.role, Result: "ok"})
	})
}

// Settings that do not touch the network.
type Settings struct {
	Label   string `json:"label"`
	Audit   bool   `json:"auditEnabled"`
	History bool   `json:"historyEnabled"`
	// Kept says that numbers of the past are on the disk, also when history is off.
	Kept bool `json:"historyKept"`
}

var onOff = map[bool]string{true: "on", false: "off"}

func (s *Server) settings(c *call) (any, error) {
	var out Settings
	err := s.Store.Do(c.Context(), func(t *gatewaystore.Tx) error {
		i, err := t.Installation()
		if err != nil {
			return err
		}
		a, err := t.Setting("audit", "on")
		if err != nil {
			return err
		}
		h, err := t.Setting("history", "off")
		out = Settings{Label: i.Label, Audit: a == "on", History: h == "on", Kept: s.Metrics.Kept()}
		return err
	})
	return out, err
}

func (s *Server) saveSettings(c *call) (any, error) {
	var q struct {
		Label   *string `json:"label"`
		Audit   *bool   `json:"auditEnabled"`
		History *bool   `json:"historyEnabled"`
	}
	if err := c.into(&q); err != nil {
		return nil, err
	}
	if q.Label != nil && !invite.ValidName(*q.Label) {
		return nil, refuse("INVALID_REQUEST", "name")
	}
	if q.History != nil {
		// The file first: "off" in the settings has to mean that nothing is written.
		if err := s.Metrics.History(*q.History); err != nil {
			return nil, err
		}
	}
	if err := s.Store.Do(c.Context(), func(t *gatewaystore.Tx) error {
		if err := t.Audit(gatewaystore.Event{Type: "settings.changed", Role: c.role, Result: "ok"}); err != nil {
			return err
		}
		if q.Label != nil {
			if err := t.SetLabel(*q.Label); err != nil {
				return err
			}
		}
		if q.Audit != nil {
			if err := t.Set("audit", onOff[*q.Audit]); err != nil {
				return err
			}
		}
		if q.History != nil {
			return t.Set("history", onOff[*q.History])
		}
		return nil
	}); err != nil {
		return nil, err
	}
	s.Events.Publish(TopicSettings)
	if q.Label != nil {
		s.Events.Publish(TopicIdentity)
	}
	return s.settings(c)
}

func (s *Server) backup(c *call) (any, error) {
	var b gatewaystore.Backup
	if err := s.Store.Do(c.Context(), func(t *gatewaystore.Tx) (err error) {
		if b, err = t.Export(s.Devices.Who().GatewayKey); err != nil {
			return err
		}
		return t.Audit(gatewaystore.Event{Type: "backup.made", Role: c.role, Result: "ok"})
	}); err != nil {
		return nil, missing(err, "policy")
	}
	raw, err := b.Encode()
	if err != nil {
		return nil, err
	}
	c.raw = true
	c.w.Header().Set("Content-Disposition", `attachment; filename="cavevpn-gateway-backup.json"`)
	s.write(c.w, http.StatusOK, raw)
	return nil, nil
}

func (s *Server) readBackup(c *call) (b gatewaystore.Backup, sameGateway bool, err error) {
	b, err = gatewaystore.DecodeBackup(c.body)
	switch {
	case errors.Is(err, gatewaystore.ErrNewer):
		err = refuse("SCHEMA_UNSUPPORTED", "backup")
	case err != nil:
		err = refuse("INVALID_REQUEST", "backup")
	}
	return b, b.GatewayKey == s.Devices.Who().GatewayKey, err
}

// BackupFinding is what a backup would do that only the owner can judge.
type BackupFinding struct {
	SameGateway bool          `json:"sameGateway"`
	Devices     int           `json:"devices"`
	Doubts      []DeviceDoubt `json:"doubts"`
	Renamed     []Renamed     `json:"renamed"` // groups and profiles that exist now
}

// DeviceDoubt is a device of a backup that this gateway does not know, or knows
// differently. Now is nil in the first case.
type DeviceDoubt struct {
	Code string      `json:"code"`
	File DeviceFact  `json:"file"`
	Now  *DeviceFact `json:"now"`
}

type DeviceFact struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Group   string `json:"group"`
	Address string `json:"address"`
	Ends    string `json:"ends"` // of a guest, else empty
}

type Renamed struct {
	Kind string `json:"kind"` // group | profile
	Now  string `json:"now"`
	File string `json:"file"`
}

// checkBackup says what a backup would bring and changes nothing.
func (s *Server) checkBackup(c *call) (any, error) {
	b, same, err := s.readBackup(c)
	if err != nil {
		return nil, err
	}
	out := BackupFinding{SameGateway: same, Devices: len(b.Devices), Doubts: []DeviceDoubt{}, Renamed: []Renamed{}}
	if !same { // on another gateway every device has to be confirmed again anyway
		return out, nil
	}
	return out, s.Store.Do(c.Context(), func(t *gatewaystore.Tx) error {
		groups, err := t.Groups()
		if err != nil {
			return err
		}
		profiles, err := t.ProfileNames()
		if err != nil {
			return err
		}
		// A group is called what it is called now. The file could give the group
		// of the guests the name of another one.
		names := map[string]string{}
		for _, g := range b.Groups {
			names[g.ID] = g.Name
		}
		for _, g := range groups {
			if file, ok := names[g.ID]; ok && file != g.Name {
				out.Renamed = append(out.Renamed, Renamed{"group", g.Name, file})
			}
			names[g.ID] = g.Name
		}
		for _, id := range slices.Sorted(maps.Keys(profiles)) {
			if file, ok := b.Profiles[id]; ok && file != profiles[id] {
				out.Renamed = append(out.Renamed, Renamed{"profile", profiles[id], file})
			}
		}
		fact := func(id, name, group string, index int, end *time.Time) DeviceFact {
			at, ends := "-", ""
			if v4, _, ok := s.Host.Device(index); ok {
				at = v4.Addr().String()
			}
			if end != nil {
				ends = end.UTC().Format(time.RFC3339)
			}
			return DeviceFact{id, name, names[group], at, ends}
		}
		list, err := t.Doubts(b)
		for _, d := range list {
			x := DeviceDoubt{Code: netstate.KeyCode(d.Device.PublicKey), File: fact(d.Device.ID, d.Device.Name, d.Device.GroupID, d.Device.AddressIndex, d.Device.AccessEndsAt)}
			if n := d.Now; n != nil {
				now := fact(n.ID, n.Name, n.GroupID, n.AddressIndex, n.AccessEndsAt)
				x.Now = &now
			}
			out.Doubts = append(out.Doubts, x)
		}
		return err
	})
}

// restore puts devices and names back at once and returns the preview of the
// policy, which then goes through a change like any other. A device whose
// group the policy in force does not know has no way out until then. A device
// this gateway does not know, or knows differently, gets in only when the owner
// named it.
func (s *Server) restore(c *call) (any, error) {
	b, same, err := s.readBackup(c)
	if err != nil {
		return nil, err
	}
	cur, err := s.Changes.Current(c.Context())
	if err != nil {
		return nil, err
	}
	if cur != nil && cur.Stage == gatewaystore.Waiting {
		return nil, refuse("BUSY", "change-waiting")
	}
	p, err := s.Changes.Replace(c.Context(), s.by(c), b.Policy)
	if err != nil {
		return nil, err
	}
	expired := 0
	if err := s.Store.Do(c.Context(), func(t *gatewaystore.Tx) (err error) {
		if expired, err = t.Import(b, same, c.URL.Query()["device"]); err != nil {
			return err
		}
		return t.Audit(gatewaystore.Event{Type: "backup.restored", Role: c.role, Result: "ok"})
	}); err != nil {
		return nil, missing(err, "backup")
	}
	if err := s.Metrics.History(b.Settings["history"] == "on"); err != nil {
		return nil, err
	}
	if err := s.Devices.Reconcile(c.Context(), nil); err != nil {
		return nil, err
	}
	s.Events.Publish(TopicIdentity)
	s.Events.Publish(TopicSettings) // wakes the screens it has signed out, too
	return map[string]any{"preview": p, "sameGateway": same, "devices": len(b.Devices), "expired": expired}, nil
}
