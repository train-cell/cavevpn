//go:build linux

package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/train-cell/cavevpn/internal/api"
	"github.com/train-cell/cavevpn/internal/changes"
	"github.com/train-cell/cavevpn/internal/exitrole"
	"github.com/train-cell/cavevpn/internal/gatewayhost"
	"github.com/train-cell/cavevpn/internal/gatewaystore"
	"github.com/train-cell/cavevpn/internal/invite"
	"github.com/train-cell/cavevpn/internal/nethelper"
	"github.com/train-cell/cavevpn/internal/netstate"
	"github.com/train-cell/cavevpn/internal/wgconf"
)

// console talks to the daemon over the socket only root can open. Every
// request has its own connection, which also makes it fit to confirm a change.
var console = &http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
	return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", gatewayhost.Console)
}}}

func (c *cli) api(ctx context.Context, method, path string, body, into any) error {
	var r io.Reader
	switch b := body.(type) {
	case nil:
	case []byte:
		r = bytes.NewReader(b)
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			return err
		}
		r = bytes.NewReader(raw)
	}
	q, err := http.NewRequestWithContext(ctx, method, "http://console"+path, r)
	if err != nil {
		return err
	}
	var key [16]byte
	if _, err := rand.Read(key[:]); err != nil {
		return err
	}
	q.Header.Set("Content-Type", "application/json")
	q.Header.Set("Idempotency-Key", hex.EncodeToString(key[:]))
	res, err := console.Do(q)
	if err != nil {
		return nethelper.Refuse("AGENT_UNREACHABLE", "daemon")
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return nethelper.Refuse("AGENT_UNREACHABLE", "daemon")
	}
	if res.StatusCode >= 400 {
		var p api.Problem
		if json.Unmarshal(raw, &p) != nil {
			return nethelper.Refuse("INTERNAL", "answer")
		}
		d, _ := p.SafeParams["detail"].(string)
		return nethelper.Refuse(p.ReasonCode, d)
	}
	if b, ok := into.(*[]byte); ok {
		*b = raw
		return nil
	}
	if into == nil {
		return nil
	}
	return json.Unmarshal(raw, into)
}

// patient waits for a daemon that was started a moment ago.
func (c *cli) patient(ctx context.Context, method, path string, into any) error {
	var err error
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end) && ctx.Err() == nil; time.Sleep(200 * time.Millisecond) {
		if err = c.api(ctx, method, path, nil, into); nethelper.Code(err) != "AGENT_UNREACHABLE" {
			return err
		}
	}
	return err
}

func (c *cli) gateway(name string, args []string, define func(*flag.FlagSet), most int) ([]string, error) {
	words, err := c.options(name, args, define)
	if err != nil {
		return nil, err
	}
	if len(words) > most {
		return nil, c.noWords(words[most:])
	}
	_, err = c.host(netstate.RoleGateway)
	return words, err
}

func none(*flag.FlagSet) {}

type deviceList struct {
	Devices    []api.DeviceView `json:"devices"`
	ObservedAt *time.Time       `json:"observedAt"`
}

var deviceStates = map[string][2]string{
	"invited": {"invited", "προσκεκλημένη"}, "pending": {"waits for its confirmation", "περιμένει επιβεβαίωση"}, "active": {"active", "ενεργή"},
	"revoked": {"revoked", "αποκλεισμένη"}, "expired": {"expired", "έληξε"},
}

func (c *cli) devices(ctx context.Context, args []string) error {
	if _, err := c.gateway("devices", args, none, 0); err != nil {
		return err
	}
	var l deviceList
	if err := c.api(ctx, "GET", "/v1/devices", nil, &l); err != nil {
		return err
	}
	if len(l.Devices) == 0 {
		c.say("No device has joined yet. Add one in the panel.", "Καμία συσκευή δεν έχει μπει ακόμη. Πρόσθεσε μία από τον πίνακα.")
		return nil
	}
	fmt.Fprintf(c.out, "%-24s %-30s %-24s %s\n", c.tr("Device", "Συσκευή"), c.tr("Fingerprint", "Αποτύπωμα"), c.tr("State", "Κατάσταση"), c.tr("Last connection", "Τελευταία σύνδεση"))
	for _, d := range l.Devices {
		last := c.tr("never", "ποτέ")
		switch {
		case l.ObservedAt == nil:
			last = c.tr("unknown, the network helper does not answer", "άγνωστη, ο βοηθός δικτύου δεν απαντά")
		case d.InForce != nil && !*d.InForce:
			last = c.tr("not in force yet", "δεν ισχύει ακόμη")
		case d.LastHandshake != nil:
			last = c.ago(l.ObservedAt.Sub(*d.LastHandshake))
		}
		s := deviceStates[d.Status]
		fmt.Fprintf(c.out, "%-24s %-30s %-24s %s\n", printable(d.Name), d.Code, c.tr(s[0], s[1]), last)
	}
	return nil
}

func (c *cli) revoke(ctx context.Context, args []string) error {
	var yes bool
	words, err := c.gateway("revoke", args, func(f *flag.FlagSet) { f.BoolVar(&yes, "yes", false, "do not ask, for scripts") }, 1)
	if err != nil {
		return err
	}
	if len(words) == 0 {
		return usageError{c.tr("Which device? sudo cavectl devices shows them.", "Ποια συσκευή; Η sudo cavectl devices τις δείχνει.")}
	}
	var l deviceList
	err = c.api(ctx, "GET", "/v1/devices", nil, &l)
	if nethelper.Code(err) == "AGENT_UNREACHABLE" {
		return c.revokeDirectly(ctx, words[0], yes)
	}
	if err != nil {
		return err
	}
	var found []api.DeviceView
	for _, d := range l.Devices {
		if d.Status != "active" && d.Status != "pending" {
			continue
		}
		if d.ID == words[0] || netstate.SameCode(d.Code, words[0]) || strings.EqualFold(d.Name, words[0]) {
			found = append(found, d)
		}
	}
	switch len(found) {
	case 0:
		return nethelper.Refuse("NOT_FOUND", "device")
	case 1:
	default:
		return usageError{c.tr("Several devices have this name. Use the fingerprint instead.", "Πολλές συσκευές έχουν αυτό το όνομα. Χρησιμοποίησε το αποτύπωμα.")}
	}
	if !yes {
		if err := c.ask("Revoke %s? Its connections end now, and its key never works here again.", "Να αποκλειστεί η συσκευή %s; Οι συνδέσεις της κλείνουν τώρα και το κλειδί της δεν ξαναδουλεύει εδώ.", printable(found[0].Name)); err != nil {
			return err
		}
	}
	if err := c.api(ctx, "POST", "/v1/devices/"+found[0].ID+"/revoke", nil, nil); err != nil {
		return err
	}
	c.say("Revoked.", "Αποκλείστηκε.")
	return nil
}

// revokeDirectly asks the helper when the daemon is down. The daemon learns
// about it when it is back, and a revocation always wins.
func (c *cli) revokeDirectly(ctx context.Context, code string, yes bool) error {
	h := nethelper.NewClient(nethelper.Socket)
	defer h.Close()
	peers, err := h.Peers(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(peers, func(p netstate.Peer) bool {
		return p.ID == code || netstate.SameCode(netstate.KeyCode(p.PublicKey), code)
	})
	if i < 0 {
		return usageError{c.tr("The gateway service does not answer, so names are not known. Use the fingerprint of the device.", "Η υπηρεσία της πύλης δεν απαντά, οπότε τα ονόματα δεν είναι γνωστά. Χρησιμοποίησε το αποτύπωμα της συσκευής.")}
	}
	if !yes {
		if err := c.ask("Revoke the device %s?", "Να αποκλειστεί η συσκευή %s;", netstate.KeyCode(peers[i].PublicKey)); err != nil {
			return err
		}
	}
	if err := h.RevokePeer(ctx, peers[i].ID); err != nil {
		return err
	}
	c.say("Revoked. The list in the panel follows when the service is back.", "Αποκλείστηκε. Η λίστα στον πίνακα θα ενημερωθεί όταν επιστρέψει η υπηρεσία.")
	return nil
}

func (c *cli) rollback(ctx context.Context, args []string) error {
	if _, err := c.gateway("rollback", args, none, 0); err != nil {
		return err
	}
	var cur struct {
		Change *changes.State `json:"change"`
	}
	err := c.api(ctx, "GET", "/v1/changes/current", nil, &cur)
	if nethelper.Code(err) == "AGENT_UNREACHABLE" { // the helper can do it alone
		h := nethelper.NewClient(nethelper.Socket)
		defer h.Close()
		st, err := h.Status(ctx)
		if err != nil {
			return err
		}
		if st.Pending == nil {
			return nethelper.Refuse("NOT_FOUND", "change")
		}
		_, err = h.Rollback(ctx, st.Pending.ChangeID)
		if err == nil {
			c.say("The setup before is in force again.", "Ισχύει ξανά η προηγούμενη ρύθμιση.")
		}
		return err
	}
	if err != nil {
		return err
	}
	if cur.Change == nil || cur.Change.Stage != gatewaystore.Waiting {
		return nethelper.Refuse("NOT_FOUND", "change")
	}
	if err := c.api(ctx, "POST", "/v1/changes/"+cur.Change.Preview.ChangeID+"/rollback", nil, nil); err != nil {
		return err
	}
	c.say("The setup before is in force again.", "Ισχύει ξανά η προηγούμενη ρύθμιση.")
	return nil
}

func (c *cli) reopen(ctx context.Context, args []string) error {
	var yes bool
	words, err := c.gateway("reopen", args, func(f *flag.FlagSet) { f.BoolVar(&yes, "yes", false, "do not ask, for scripts") }, 1)
	if err != nil {
		return err
	}
	var st api.StatusView
	if err := c.api(ctx, "GET", "/v1/status", nil, &st); err != nil {
		return err
	}
	var held []api.GroupView
	for _, g := range st.Groups {
		if g.Held && (len(words) == 0 || g.ID == words[0] || strings.EqualFold(g.Name, words[0])) {
			held = append(held, g)
		}
	}
	if len(held) == 0 {
		return nethelper.Refuse("NOT_FOUND", "group")
	}
	for _, g := range held {
		i := slices.IndexFunc(st.Profiles, func(p api.ProfileView) bool { return p.ID == g.ProfileID })
		if !yes {
			if err := c.ask("Devices of %s will use the profile %s again, which hides less than the one that was undone. Continue?", "Οι συσκευές της ομάδας %s θα χρησιμοποιούν ξανά το προφίλ %s, που κρύβει λιγότερα από αυτό που αναιρέθηκε. Να συνεχίσω;", printable(g.Name), printable(st.Profiles[max(i, 0)].Name)); err != nil {
				return err
			}
		}
		if err := c.api(ctx, "POST", "/v1/groups/"+g.ID+"/reopen", nil, nil); err != nil {
			return err
		}
	}
	c.say("Done.", "Έγινε.")
	return nil
}

func (c *cli) backup(ctx context.Context, args []string) error {
	var out string
	if _, err := c.gateway("backup", args, func(f *flag.FlagSet) {
		f.StringVar(&out, "out", "", "where to write the file (default cavevpn-gateway-backup.json here)")
	}, 0); err != nil {
		return err
	}
	to, err := c.place(out, "cavevpn-gateway-backup.json", !c.tty)
	if err != nil {
		return err
	}
	var raw []byte
	if err := c.api(ctx, "POST", "/v1/backups", nil, &raw); err != nil {
		return err
	}
	if err := to.write(raw); err != nil {
		return err
	}
	c.say("Backup: %s", "Αντίγραφο: %s", to.path)
	c.say("It holds devices, groups, profiles and settings, but no private key and no password. On another machine every device has to be confirmed again.", "Περιέχει συσκευές, ομάδες, προφίλ και ρυθμίσεις, αλλά κανένα ιδιωτικό κλειδί και κανέναν κωδικό. Σε άλλο μηχάνημα κάθε συσκευή χρειάζεται νέα επιβεβαίωση.")
	return nil
}

var riskWords = map[string][2]string{"reduces-protection": {"less protection", "λιγότερη προστασία"}, "interrupts-traffic": {"connections end", "κλείνουν συνδέσεις"}}

// doubts prints what a backup would change about devices, in words a person
// can compare: "group: Guests -> Home".
func (c *cli) doubts(f api.BackupFinding) {
	title := false
	for _, d := range f.Doubts {
		if d.Now != nil {
			continue
		}
		if !title {
			c.say("This gateway does not know these devices of the backup now:", "Η πύλη δεν γνωρίζει τώρα αυτές τις συσκευές του αντιγράφου:")
			title = true
		}
		fmt.Fprintf(c.out, "  %s  %s (%s)\n", d.Code, printable(d.File.Name), printable(d.File.Group))
	}
	title = false
	for _, d := range f.Doubts {
		if d.Now == nil {
			continue
		}
		if !title {
			c.say("The gateway has these devices now, and the backup would change them:", "Η πύλη έχει τώρα αυτές τις συσκευές και το αντίγραφο θα τις άλλαζε:")
			title = true
		}
		fmt.Fprintf(c.out, "  %s  %s\n", d.Code, printable(d.Now.Name))
		for _, x := range []struct{ what, now, file string }{
			{c.tr("name", "όνομα"), d.Now.Name, d.File.Name},
			{c.tr("group", "ομάδα"), d.Now.Group, d.File.Group},
			{c.tr("address", "διεύθυνση"), d.Now.Address, d.File.Address},
			{c.tr("entry", "εγγραφή"), d.Now.ID, d.File.ID},
			{c.tr("end of access", "λήξη πρόσβασης"), cmp.Or(d.Now.Ends, "-"), cmp.Or(d.File.Ends, "-")},
		} {
			if x.now != x.file {
				fmt.Fprintf(c.out, "      %s: %s -> %s\n", x.what, printable(x.now), printable(x.file))
			}
		}
	}
	if len(f.Renamed) > 0 {
		c.say("These names would change:", "Αυτά τα ονόματα θα άλλαζαν:")
		for _, r := range f.Renamed {
			kind := c.tr("group", "ομάδα")
			if r.Kind == "profile" {
				kind = c.tr("path", "διαδρομή")
			}
			fmt.Fprintf(c.out, "  %s: %s -> %s\n", kind, printable(r.Now), printable(r.File))
		}
	}
}

func (c *cli) restore(ctx context.Context, args []string) error {
	var yes, admit bool
	words, err := c.gateway("restore", args, func(f *flag.FlagSet) {
		f.BoolVar(&yes, "yes", false, "do not ask, for scripts. Devices this gateway does not know, or knows differently, come back as expired")
		f.BoolVar(&admit, "accept-unknown-devices", false, "let devices in that this gateway does not know now, or knows with another name, group or address")
	}, 1)
	if err != nil {
		return err
	}
	if len(words) == 0 {
		return usageError{c.tr("Which file? cavectl restore <file>", "Ποιο αρχείο; cavectl restore <αρχείο>")}
	}
	raw, err := os.ReadFile(words[0])
	if err != nil {
		return err
	}
	b, err := gatewaystore.DecodeBackup(raw)
	if errors.Is(err, gatewaystore.ErrNewer) {
		return nethelper.Refuse("SCHEMA_UNSUPPORTED", "backup")
	}
	if err != nil {
		return nethelper.Refuse("INVALID_REQUEST", "backup")
	}
	c.say("Backup of %s from %s with %d devices.", "Αντίγραφο της πύλης %s από %s με %d συσκευές.", printable(b.Label), b.CreatedAt.Local().Format("2006-01-02 15:04"), len(b.Devices))
	c.say("Devices that joined after it lose their access for good. Everybody is signed out of the panel. Revoked devices stay revoked.", "Συσκευές που μπήκαν μετά χάνουν οριστικά την πρόσβαση. Όλοι αποσυνδέονται από τον πίνακα. Οι αποκλεισμένες συσκευές μένουν αποκλεισμένες.")
	var found api.BackupFinding
	if err := c.api(ctx, "POST", "/v1/console/restore/check", raw, &found); err != nil {
		return err
	}
	c.doubts(found)
	if !yes {
		if err := c.ask("Restore it?", "Να γίνει επαναφορά;"); err != nil {
			return err
		}
	}
	path := "/v1/console/restore"
	if len(found.Doubts) > 0 {
		if !admit && !yes {
			c.say("Whoever can write to the file can add a device of their own, or give it the name and the group of another one. Compare each code above with the one the device shows.", "Όποιος μπορεί να γράψει στο αρχείο μπορεί να βάλει δική του συσκευή ή να της δώσει το όνομα και την ομάδα μιας άλλης. Σύγκρινε κάθε κωδικό πιο πάνω με αυτόν που δείχνει η συσκευή.")
			admit = c.ask("Is all of this right, and should these devices get in as the backup says? With no they come back as expired and you invite them again.", "Είναι όλα σωστά και να μπουν αυτές οι συσκευές όπως λέει το αντίγραφο; Με όχι επανέρχονται ως ληγμένες και τις καλείς ξανά.") == nil
		}
		if admit {
			// Only the ones that were shown. The gateway looks again.
			ids := url.Values{}
			for _, d := range found.Doubts {
				ids.Add("device", d.File.ID)
			}
			path += "?" + ids.Encode()
		}
	}
	var r struct {
		Preview     changes.Preview `json:"preview"`
		SameGateway bool            `json:"sameGateway"`
		Expired     int             `json:"expired"`
	}
	if err := c.api(ctx, "POST", path, raw, &r); err != nil {
		return err
	}
	if !r.SameGateway {
		c.say("This machine has another key than the one in the backup, so no device can connect yet. Invite each one again in the panel.", "Το μηχάνημα έχει άλλο κλειδί από αυτό του αντιγράφου, οπότε καμία συσκευή δεν μπορεί να συνδεθεί ακόμη. Κάλεσε ξανά την καθεμία από τον πίνακα.")
	} else if r.Expired > 0 {
		c.say("Devices that came back as expired: %d. Invite each one again in the panel.", "Συσκευές που επανήλθαν ως ληγμένες: %d. Κάλεσε ξανά την καθεμία από τον πίνακα.", r.Expired)
	}
	for _, l := range r.Preview.Lines {
		before, after := "-", "-"
		if l.Before != nil {
			before = *l.Before
		}
		if l.After != nil {
			after = *l.After
		}
		risk := ""
		if w, ok := riskWords[l.Risk]; ok {
			risk = "(" + c.tr(w[0], w[1]) + ")"
		}
		fmt.Fprintf(c.out, "  %s: %s -> %s %s\n", printable(l.Path), printable(before), printable(after), risk)
	}
	for _, w := range r.Preview.Warnings {
		if w == "exit-missing" {
			c.say("A profile needs an exit this machine does not have. Its devices get no Internet until you choose one.", "Ένα προφίλ χρειάζεται έξοδο που δεν υπάρχει εδώ. Οι συσκευές του δεν έχουν διαδίκτυο μέχρι να διαλέξεις μία.")
		}
	}
	if !yes && len(r.Preview.Lines) > 0 {
		if err := c.ask("Apply the profiles and rules of the backup too?", "Να εφαρμοστούν και τα προφίλ και οι κανόνες του αντιγράφου;"); err != nil {
			c.say("Devices and names are restored. Profiles and rules stay as they were.", "Οι συσκευές και τα ονόματα επανήλθαν. Τα προφίλ και οι κανόνες μένουν όπως ήταν.")
			return nil
		}
	}
	var st changes.State
	path = "/v1/changes/" + r.Preview.ChangeID
	if err := c.api(ctx, "POST", path+"/apply", nil, &st); err != nil {
		return err
	}
	if st.Stage == gatewaystore.Waiting {
		if !yes {
			if err := c.ask("It is in force. Do your devices work? Without an answer it goes back in %d seconds.", "Εφαρμόστηκε. Λειτουργούν οι συσκευές σου; Χωρίς απάντηση γυρίζει πίσω σε %d δευτερόλεπτα.", st.RemainingMs/1000); err != nil {
				if e := c.api(ctx, "POST", path+"/rollback", nil, nil); e != nil {
					return e
				}
				return err
			}
		}
		if err := c.api(ctx, "POST", path+"/confirm", nil, &st); err != nil {
			return err
		}
	}
	c.say("Restored.", "Έγινε επαναφορά.")
	return nil
}

func (c *cli) rules(ctx context.Context, args []string) error {
	words, err := c.options("rules", args, none)
	if err := errors.Join(err, c.noWords(words)); err != nil {
		return err
	}
	h := nethelper.NewClient(nethelper.Socket)
	defer h.Close()
	r, err := h.Rules(ctx)
	if err != nil {
		return err
	}
	fmt.Fprintln(c.out, r.Main)
	for name, text := range r.Namespaces {
		fmt.Fprintf(c.out, "# %s\n%s\n", name, text)
	}
	return nil
}

func (c *cli) repair(ctx context.Context, args []string) error {
	words, err := c.options("repair", args, none)
	if err := errors.Join(err, c.noWords(words)); err != nil {
		return err
	}
	h := nethelper.NewClient(nethelper.Socket)
	defer h.Close()
	if err := h.Repair(ctx); err != nil {
		return err
	}
	c.say("Built again and checked.", "Ξαναφτιάχτηκε και ελέγχθηκε.")
	return nil
}

func (c *cli) filters(ctx context.Context, args []string) error {
	var source, license, version string
	words, err := c.gateway("filters", args, func(f *flag.FlagSet) {
		f.StringVar(&source, "source", "", "where the list comes from")
		f.StringVar(&license, "license", "", "licence of the list")
		f.StringVar(&version, "version", "", "version or date of the list")
	}, 3)
	if err != nil {
		return err
	}
	h := nethelper.NewClient(nethelper.Socket)
	defer h.Close()
	switch {
	case len(words) == 1 && words[0] == "list":
		st, err := h.Status(ctx)
		if err != nil {
			return err
		}
		for _, f := range st.Filters {
			state := c.tr("ready", "έτοιμη")
			if f.State != "ready" {
				state = c.tr("needs a list", "χρειάζεται λίστα")
			}
			fmt.Fprintf(c.out, "%-10s %-18s %8d  %s  %s\n", f.Category, state, f.Rules, f.UpdatedAt.Local().Format("2006-01-02"), printable(f.Source))
		}
		return nil
	case len(words) == 3 && words[0] == "import":
		raw, err := readLimited(words[2], 64<<20)
		if err != nil {
			return err
		}
		names := nethelper.ParseList(string(raw))
		if source == "" {
			source = "own file"
		}
		if version == "" {
			version = time.Now().UTC().Format("2006-01-02")
		}
		f, err := h.PutFilter(ctx, nethelper.FilterArgs{Category: words[1], Source: source, License: license, Version: version, Domains: names})
		if err != nil {
			return err
		}
		c.say("%d names in force for %s.", "Ισχύουν %d ονόματα για %s.", f.Rules, f.Category)
		return nil
	}
	return usageError{c.tr("cavectl filters list, or cavectl filters import <malware|phishing|trackers|ads> <file>", "cavectl filters list ή cavectl filters import <malware|phishing|trackers|ads> <αρχείο>")}
}

func readLimited(path string, most int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, most+1))
	if err == nil && int64(len(b)) > most {
		err = errors.New("the file is too large")
	}
	return b, err
}

// prepared are keys made for exits whose other side has not answered yet.
const preparedFile = gatewayhost.ConfigDir + "/exits-prepared.json"

func loadPrepared() (map[string]string, error) {
	m := map[string]string{}
	b, err := os.ReadFile(preparedFile)
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return m, err
	}
	return m, json.Unmarshal(b, &m)
}

func savePrepared(m map[string]string) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return nethelper.WriteFile(preparedFile, b, 0o600)
}

func (c *cli) exits(ctx context.Context, args []string) error {
	var label, expect string
	var yes bool
	words, err := c.gateway("exits", args, func(f *flag.FlagSet) {
		f.StringVar(&label, "label", "", "name of the exit in the panel")
		f.BoolVar(&yes, "yes", false, "do not ask, for scripts. An import then needs --expect-fingerprint")
		f.StringVar(&expect, "expect-fingerprint", "", "fingerprint the exit server shows for its own key")
	}, 2)
	if err != nil {
		return err
	}
	if label != "" && !invite.ValidName(label) {
		return usageError{c.tr("The name has to be one line of up to 64 characters.", "Το όνομα πρέπει να είναι μία γραμμή έως 64 χαρακτήρες.")}
	}
	h := nethelper.NewClient(nethelper.Socket)
	defer h.Close()
	switch {
	case len(words) == 1 && words[0] == "list":
		st, err := h.Status(ctx)
		if err != nil {
			return err
		}
		if len(st.Exits) == 0 {
			c.say("This gateway knows no exit yet.", "Η πύλη δεν γνωρίζει ακόμη καμία έξοδο.")
		}
		for _, e := range st.Exits {
			fmt.Fprintf(c.out, "%-14s %-24s %-30s %s\n", e.ID, printable(e.Label), e.Code(), e.Endpoint)
		}
		return nil
	case len(words) == 1 && words[0] == "prepare":
		id := gatewaystore.NewID("ex")
		m, err := loadPrepared()
		if err != nil {
			return err
		}
		k, err := h.PrepareExit(ctx, id)
		if err != nil {
			return err
		}
		m[k.PublicKey] = id
		if err := savePrepared(m); err != nil {
			return err
		}
		c.say("This gateway made its own key for the exit. Run on the exit server:", "Η πύλη έφτιαξε δικό της κλειδί για την έξοδο. Εκτέλεσε στον server εξόδου:")
		fmt.Fprintf(c.out, "\n    sudo cavectl exit init --device-key %s\n\n", k.PublicKey)
		c.say("or, when that server is set up already, exit add with the same key. Fingerprint to compare there: %s", "ή, αν ο server είναι ήδη έτοιμος, exit add με το ίδιο κλειδί. Αποτύπωμα για σύγκριση εκεί: %s", k.Code)
		c.say("Then bring its file here and run: sudo cavectl exits import cavevpn-exit.json", "Μετά φέρε εδώ το αρχείο του και εκτέλεσε: sudo cavectl exits import cavevpn-exit.json")
		return nil
	case len(words) == 2 && words[0] == "import":
		return c.importExit(ctx, h, words[1], label, expect, yes)
	case len(words) == 2 && words[0] == "remove":
		if !yes {
			if err := c.ask("Remove the exit %s and its key?", "Να αφαιρεθεί η έξοδος %s και το κλειδί της;", printable(words[1])); err != nil {
				return err
			}
		}
		if err := h.RemoveExit(ctx, words[1]); err != nil {
			return err
		}
		c.say("Removed.", "Αφαιρέθηκε.")
		return nil
	}
	return usageError{c.tr("cavectl exits list, prepare, import <file> or remove <id>", "cavectl exits list, prepare, import <αρχείο> ή remove <id>")}
}

func (c *cli) importExit(ctx context.Context, h *nethelper.Client, path, label, expect string, yes bool) error {
	raw, err := readLimited(path, 1<<20)
	if err != nil {
		return err
	}
	a := nethelper.ExitSaveArgs{}
	var used string // our key that this file spends
	m, err := loadPrepared()
	if err != nil {
		return err
	}
	if bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
		f, err := exitrole.Parse(raw)
		if err != nil {
			return usageError{c.tr("This file does not come from cavectl on an exit server.", "Το αρχείο δεν προέρχεται από το cavectl ενός server εξόδου.")}
		}
		id, ok := m[f.DevicePublicKey]
		if !ok {
			return usageError{c.tr("This file is for another computer. Run sudo cavectl exits prepare here first and use the key it shows.", "Το αρχείο είναι για άλλον υπολογιστή. Εκτέλεσε πρώτα εδώ sudo cavectl exits prepare και χρησιμοποίησε το κλειδί που δείχνει.")}
		}
		used = f.DevicePublicKey
		ep, err := netip.ParseAddrPort(f.Endpoint)
		if err != nil {
			return usageError{c.tr("The address of the server in this file is not valid.", "Η διεύθυνση του server στο αρχείο δεν είναι έγκυρη.")}
		}
		a.Exit = netstate.Exit{ID: id, Label: f.Label, OwnServer: true, PublicKey: f.ExitPublicKey, OwnKey: f.DevicePublicKey, Endpoint: ep, DNS: f.TunnelDNS, Expected4: f.ExpectedV4, Expected6: f.ExpectedV6, MTU: f.MTU, Keepalive: f.Keepalive}
		for _, p := range f.DeviceAddresses {
			setAddress(&a.Exit, p.Addr())
		}
	} else {
		w, bad := wgconf.Parse(raw)
		if len(bad) > 0 {
			var b strings.Builder
			for _, p := range bad {
				fmt.Fprintf(&b, "\n  %s %d: %s %s", c.tr("line", "γραμμή"), p.Line, p.Field, p.Code)
			}
			return usageError{c.tr("This WireGuard file cannot be used:", "Αυτό το αρχείο WireGuard δεν μπορεί να χρησιμοποιηθεί:") + b.String()}
		}
		ep, err := c.resolveEndpoint(ctx, w.Endpoint)
		if err != nil {
			return err
		}
		a.Exit = netstate.Exit{ID: gatewaystore.NewID("ex"), Label: "WireGuard", PublicKey: keyText(w.PublicKey), Endpoint: ep, DNS: w.DNS, MTU: w.MTU, Keepalive: w.Keepalive}
		for _, p := range w.Addresses {
			if slices.ContainsFunc(w.AllowedIPs, func(x netip.Prefix) bool { return x.Bits() == 0 && x.Addr().Is4() == p.Addr().Is4() }) {
				setAddress(&a.Exit, p.Addr())
			}
		}
		if !a.Exit.HasV4() && !a.Exit.HasV6() {
			return usageError{c.tr("This profile does not carry all traffic, so it is no exit.", "Το προφίλ δεν μεταφέρει όλη την κίνηση, άρα δεν είναι έξοδος.")}
		}
		a.PrivateKey = slices.Clone(w.PrivateKey[:])
		if w.PresharedKey != nil {
			a.PresharedKey = slices.Clone(w.PresharedKey[:])
		}
	}
	if label != "" {
		a.Exit.Label = label
	}
	if !invite.ValidName(a.Exit.Label) {
		a.Exit.Label = "Exit"
	}
	c.say("Exit: %s at %s", "Έξοδος: %s στο %s", printable(a.Exit.Label), a.Exit.Endpoint)
	c.say("Fingerprint of its key: %s", "Αποτύπωμα του κλειδιού της: %s", a.Exit.Code())
	switch {
	case expect != "":
		if !netstate.SameCode(a.Exit.Code(), expect) {
			return usageError{c.tr("This is not the fingerprint you expected. Nothing was changed.", "Δεν είναι το αποτύπωμα που περίμενες. Δεν άλλαξε τίποτα.")}
		}
	case yes:
		return usageError{c.tr("--yes needs --expect-fingerprint.", "Το --yes χρειάζεται και --expect-fingerprint.")}
	case a.Exit.OwnServer:
		if err := c.ask("Did the exit server show exactly the same?", "Έδειξε ο server εξόδου ακριβώς το ίδιο;"); err != nil {
			return err
		}
	default:
		if err := c.ask("Use this exit? Its operator can see where your devices connect to.", "Να χρησιμοποιηθεί αυτή η έξοδος; Ο πάροχός της μπορεί να δει πού συνδέονται οι συσκευές σου."); err != nil {
			return err
		}
	}
	e, err := h.SaveExit(ctx, a)
	clear(a.PrivateKey)
	if err != nil {
		return err
	}
	if used != "" {
		delete(m, used)
		if err := savePrepared(m); err != nil {
			return err
		}
	} else {
		c.say("The private key is stored now. Delete the file you imported.", "Το ιδιωτικό κλειδί αποθηκεύτηκε. Διάγραψε το αρχείο που εισήγαγες.")
	}
	c.say("Saved as %s. No device uses it until you choose it for a profile in the panel.", "Αποθηκεύτηκε ως %s. Καμία συσκευή δεν τη χρησιμοποιεί μέχρι να τη διαλέξεις για ένα προφίλ στον πίνακα.", e.ID)
	return nil
}

func setAddress(e *netstate.Exit, a netip.Addr) {
	if a = a.Unmap(); a.Is4() {
		e.Address4 = a
	} else {
		e.Address6 = a
	}
}

func keyText(k wgconf.Key) string {
	b, _ := json.Marshal(k[:]) // the usual base64 form in quotes
	return strings.Trim(string(b), `"`)
}

// resolveEndpoint turns a name into an address once, here, where the owner can
// see it. Later the gateway never asks for it again.
func (c *cli) resolveEndpoint(ctx context.Context, s string) (netip.AddrPort, error) {
	if a, err := netip.ParseAddrPort(s); err == nil {
		return a, nil
	}
	host, port, _ := net.SplitHostPort(s)
	list, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(list) == 0 {
		return netip.AddrPort{}, usageError{c.tr("The address of the exit server could not be found: ", "Δεν βρέθηκε η διεύθυνση του server εξόδου: ") + printable(host)}
	}
	return netip.ParseAddrPort(net.JoinHostPort(list[0].Unmap().String(), port))
}
