//go:build linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/train-cell/cavevpn/internal/api"
	"github.com/train-cell/cavevpn/internal/combined"
	"github.com/train-cell/cavevpn/internal/gatewayhost"
	"github.com/train-cell/cavevpn/internal/hostsetup"
	"github.com/train-cell/cavevpn/internal/invite"
	"github.com/train-cell/cavevpn/internal/nethelper"
	"github.com/train-cell/cavevpn/internal/netstate"
)

// finding is one line of the report.
type finding struct {
	Name   string `json:"name"`
	Status string `json:"status"` // ok | warning | problem | unknown
	Text   string `json:"text"`
	Fix    string `json:"fix,omitempty"`
}

type report struct {
	c    *cli
	list []finding
}

func (r *report) add(name, status string, text, fix [2]string, a ...any) {
	f := finding{Name: name, Status: status, Text: r.c.tr(text[0], text[1]), Fix: r.c.tr(fix[0], fix[1])}
	if len(a) > 0 {
		f.Text = fmt.Sprintf(f.Text, a...)
	}
	r.list = append(r.list, f)
}

func (r *report) ok(name, en, el string, a ...any) {
	r.add(name, "ok", [2]string{en, el}, [2]string{}, a...)
}

// doctor only looks. It works without a network and without the daemon, and
// says "unknown" where it could not look.
func (c *cli) doctor(ctx context.Context, args []string) error {
	var asJSON bool
	words, err := c.options("doctor", args, func(f *flag.FlagSet) { f.BoolVar(&asJSON, "json", false, "print the result for a program") })
	if err := errors.Join(err, c.noWords(words)); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	r := &report{c: c}
	h, err := gatewayhost.LoadHost(gatewayhost.HostFile)
	facts, ferr := hostsetup.Look()
	c.checkMachine(r, facts, ferr)
	if err != nil {
		r.add("setup", "problem", [2]string{"%s", "%s"}, [2]string{}, c.explain(err))
	} else {
		c.checkSetup(ctx, r, h, facts)
	}
	bad := slices.ContainsFunc(r.list, func(f finding) bool { return f.Status == "problem" })
	if asJSON {
		b, err := json.MarshalIndent(map[string]any{"version": gatewayhost.Version, "healthy": !bad, "findings": r.list}, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(c.out, string(b))
	} else {
		mark := map[string]string{"ok": c.tr("ok", "εντάξει"), "warning": c.tr("note", "προσοχή"), "problem": c.tr("PROBLEM", "ΠΡΟΒΛΗΜΑ"), "unknown": c.tr("unknown", "άγνωστο")}
		for _, f := range r.list {
			fmt.Fprintf(c.out, "%-10s %s\n", mark[f.Status], f.Text)
			if f.Fix != "" {
				fmt.Fprintf(c.out, "%-10s %s\n", "", f.Fix)
			}
		}
	}
	if bad {
		return errFound
	}
	return nil
}

func (c *cli) checkMachine(r *report, f hostsetup.Facts, err error) {
	if err != nil {
		r.add("machine", "unknown", [2]string{"The network of this machine could not be read.", "Το δίκτυο του μηχανήματος δεν διαβάστηκε."}, [2]string{})
		return
	}
	if len(f.Missing) > 0 {
		r.add("programs", "problem", [2]string{"Programs are missing: %s", "Λείπουν προγράμματα: %s"}, [2]string{"Install them with: sudo apt install nftables unbound dns-root-data", "Εγκατάστησέ τα με: sudo apt install nftables unbound dns-root-data"}, strings.Join(f.Missing, ", "))
	} else {
		r.ok("programs", "All programs are installed.", "Όλα τα προγράμματα είναι εγκατεστημένα.")
	}
	var s unix.Statfs_t
	if unix.Statfs("/var/lib", &s) == nil {
		free := uint64(s.Bavail) * uint64(s.Bsize) / (1 << 20)
		if free < 200 {
			r.add("disk", "problem", [2]string{"Only %d MB are free on the disk.", "Μένουν μόνο %d MB στον δίσκο."}, [2]string{"Free some space. Without it no change can be stored.", "Ελευθέρωσε χώρο. Χωρίς αυτόν δεν αποθηκεύεται καμία αλλαγή."}, free)
		} else {
			r.ok("disk", "There is enough space on the disk.", "Υπάρχει αρκετός χώρος στον δίσκο.")
		}
	}
	if out, err := exec.Command("timedatectl", "show", "--property=NTPSynchronized", "--value").Output(); err == nil {
		if strings.TrimSpace(string(out)) == "yes" {
			r.ok("clock", "The clock is set from the network.", "Το ρολόι ρυθμίζεται από το δίκτυο.")
		} else {
			r.add("clock", "warning", [2]string{"The clock is not set from the network. A wrong time makes encrypted name lookups fail.", "Το ρολόι δεν ρυθμίζεται από το δίκτυο. Με λάθος ώρα αποτυγχάνουν τα κρυπτογραφημένα ερωτήματα ονομάτων."}, [2]string{"Check it with: timedatectl", "Έλεγξέ το με: timedatectl"})
		}
	}
	if p, err := hostsetup.LoadPending(); err == nil && p != nil {
		r.add("confirm", "warning", [2]string{"A setup waits for confirmation until %s.", "Μια ρύθμιση περιμένει επιβεβαίωση έως τις %s."}, [2]string{"Confirm it from a new SSH connection, or go back with: sudo cavectl undo", "Επιβεβαίωσέ την από νέα σύνδεση SSH ή γύρισε πίσω με: sudo cavectl undo"}, p.Until.Local().Format("15:04"))
	}
}

// confined reads the kernel's list. Without our profile the resolvers fall
// under the one the distribution has for unbound, which does not let them read
// their configuration.
func confined(profiles string) (ours, distribution string) {
	for l := range strings.Lines(profiles) {
		name, mode, _ := strings.Cut(strings.TrimSuffix(strings.TrimSpace(l), ")"), " (")
		switch name {
		case "cavevpn-resolver":
			ours = mode
		case "unbound", "/usr/sbin/unbound":
			distribution = mode
		}
	}
	return ours, distribution
}

func (c *cli) checkConfinement(r *report) {
	b, err := os.ReadFile("/sys/kernel/security/apparmor/profiles")
	if errors.Is(err, os.ErrNotExist) {
		return // this kernel runs without AppArmor
	}
	const load = "sudo apparmor_parser -r /etc/apparmor.d/cavevpn-resolver"
	switch mode, theirs := confined(string(b)); {
	case err != nil:
		r.add("confinement", "unknown", [2]string{"The rules of AppArmor could not be read.", "Οι κανόνες του AppArmor δεν διαβάστηκαν."}, [2]string{})
	case mode == "" && theirs != "enforce":
		r.add("confinement", "warning", [2]string{"The name service runs without the protection of AppArmor.", "Η υπηρεσία ονομάτων τρέχει χωρίς την προστασία του AppArmor."},
			[2]string{"Install the package apparmor. Then run: " + load, "Εγκατάστησε το πακέτο apparmor. Μετά εκτέλεσε: " + load})
	case mode == "":
		r.add("confinement", "problem", [2]string{"AppArmor does not know the profile of the name service, so it stops the name service from starting.", "Το AppArmor δεν έχει το προφίλ της υπηρεσίας ονομάτων, γι' αυτό δεν την αφήνει να ξεκινήσει."},
			[2]string{"Load it with: " + load, "Φόρτωσέ το με: " + load})
	case mode != "enforce":
		r.add("confinement", "warning", [2]string{"AppArmor only watches the name service and stops nothing.", "Το AppArmor μόνο παρακολουθεί την υπηρεσία ονομάτων και δεν εμποδίζει τίποτα."},
			[2]string{"Turn it on with: " + load, "Ενεργοποίησέ το με: " + load})
	default:
		r.ok("confinement", "The name service may only touch its own files.", "Η υπηρεσία ονομάτων αγγίζει μόνο τα δικά της αρχεία.")
	}
}

func active(unit string) bool {
	return exec.Command("systemctl", "is-active", "--quiet", unit).Run() == nil
}

func (c *cli) checkSetup(ctx context.Context, r *report, h netstate.Host, f hostsetup.Facts) {
	c.checkConfinement(r)
	services := []string{"cavevpn-net-helper"}
	if h.Role == netstate.RoleGateway {
		services = append(services, "cavevpn-gatewayd")
	}
	for _, s := range services {
		if active(s) {
			r.ok("service", "%s runs.", "Η υπηρεσία %s λειτουργεί.", s)
		} else {
			r.add("service", "problem", [2]string{"%s does not run.", "Η υπηρεσία %s δεν λειτουργεί."}, [2]string{"See why with: journalctl -u " + s + " -n 50. Start it with: sudo systemctl restart " + s, "Δες τον λόγο με: journalctl -u " + s + " -n 50. Ξεκίνα την με: sudo systemctl restart " + s}, s)
		}
	}
	c.checkReach(r, h, f)

	client := nethelper.NewClient(nethelper.Socket)
	defer client.Close()
	st, err := client.Status(ctx)
	if err != nil {
		r.add("network", "unknown", [2]string{"The network helper does not answer, so nobody can say what the firewall and the tunnel do.", "Ο βοηθός δικτύου δεν απαντά, οπότε δεν είναι γνωστό τι κάνουν το firewall και η σήραγγα."}, [2]string{"Restart it with: sudo systemctl restart cavevpn-net-helper", "Επανεκκίνησέ τον με: sudo systemctl restart cavevpn-net-helper"})
		return
	}
	if st.TunnelUp {
		r.ok("tunnel", "The tunnel accepts devices.", "Η σήραγγα δέχεται συσκευές.")
	} else {
		r.add("tunnel", "problem", [2]string{"The tunnel is off.", "Η σήραγγα είναι κλειστή."}, repairIt)
	}
	switch {
	case st.RulesIntact == nil:
		r.add("rules", "unknown", [2]string{"The firewall rules could not be compared.", "Οι κανόνες firewall δεν μπόρεσαν να συγκριθούν."}, repairIt)
	case !*st.RulesIntact:
		r.add("rules", "problem", [2]string{"Another program changed our firewall rules.", "Άλλο πρόγραμμα άλλαξε τους κανόνες firewall μας."}, repairIt)
	default:
		r.ok("rules", "The firewall rules are in force and unchanged.", "Οι κανόνες firewall ισχύουν χωρίς αλλαγές.")
	}
	if st.Unknown > 0 {
		r.add("peers", "problem", [2]string{"The tunnel knows %d devices that are not on the list.", "Η σήραγγα γνωρίζει %d συσκευές που δεν είναι στη λίστα."}, repairIt, st.Unknown)
	}
	c.checkSetAside(r, st)
	c.checkProfiles(ctx, r, h, client, st)
	for _, g := range st.Held {
		r.add("held", "warning", [2]string{"The group %s is on hold, because a change that hid more was undone without anybody confirming it.", "Η ομάδα %s είναι σε αναμονή, γιατί μια αλλαγή που έκρυβε περισσότερα αναιρέθηκε χωρίς επιβεβαίωση."}, [2]string{"Allow the weaker profile with: sudo cavectl reopen " + g, "Επίτρεψε το πιο αδύναμο προφίλ με: sudo cavectl reopen " + g}, g)
	}
	if st.Pending != nil {
		r.add("change", "warning", [2]string{"A change waits for confirmation for %d more seconds.", "Μια αλλαγή περιμένει επιβεβαίωση για ακόμη %d δευτερόλεπτα."}, [2]string{"Confirm it in the panel, or undo it with: sudo cavectl rollback", "Επιβεβαίωσέ την στον πίνακα ή αναίρεσέ την με: sudo cavectl rollback"}, int(st.Pending.Remaining.Seconds()))
	}
	if h.Role == netstate.RoleGateway {
		var id api.StatusView
		if err := c.api(ctx, "GET", "/v1/status", nil, &id); err != nil {
			r.add("panel", "problem", [2]string{"The admin panel does not answer.", "Ο πίνακας διαχείρισης δεν απαντά."}, [2]string{"See why with: journalctl -u cavevpn-gatewayd -n 50", "Δες τον λόγο με: journalctl -u cavevpn-gatewayd -n 50"})
		} else {
			r.ok("panel", "The admin panel answers on this machine only, at http://localhost:%d", "Ο πίνακας διαχείρισης απαντά μόνο σε αυτό το μηχάνημα, στο http://localhost:%d", gatewayhost.PanelPort)
		}
	}
}

var repairIt = [2]string{"Build it again with: sudo cavectl repair", "Ξαναφτιάξ' το με: sudo cavectl repair"}

// stateDir is where the network helper keeps its own files.
const stateDir = "/var/lib/cavevpn-net/"

// checkSetAside tells about files that were damaged. The helper starts without
// them, and full protection may be closed because of it.
func (c *cli) checkSetAside(r *report, st nethelper.Status) {
	for _, f := range st.SetAside {
		r.add("damaged-file", "warning", [2]string{"The list of exits with a wrong address was damaged and is kept as %s. Every exit counts as wrong until its address is seen right, so full protection may be closed.", "Η λίστα με τις εξόδους που είχαν λάθος διεύθυνση ήταν κατεστραμμένη και κρατήθηκε ως %s. Κάθε έξοδος μετρά ως λάθος μέχρι να φανεί η σωστή διεύθυνσή της, οπότε η Πλήρης προστασία μπορεί να είναι κλειστή."},
			[2]string{"Check the disk. When everything is open again, delete the file: sudo rm " + stateDir + f, "Έλεγξε τον δίσκο. Όταν όλα είναι πάλι ανοιχτά, σβήσε το αρχείο: sudo rm " + stateDir + f}, stateDir+f)
	}
}

func (c *cli) checkReach(r *report, h netstate.Host, f hostsetup.Facts) {
	var here []netip.Addr
	for _, i := range f.Interfaces {
		for _, a := range i.Addresses {
			here = append(here, a.Addr())
		}
	}
	if h.Role == netstate.RoleGateway && len(here) > 0 && !slices.ContainsFunc(h.Endpoints, func(a netip.Addr) bool { return slices.Contains(here, a) }) {
		r.add("address", "problem", [2]string{"This machine no longer has the address %s that your devices dial.", "Το μηχάνημα δεν έχει πια τη διεύθυνση %s που καλούν οι συσκευές σου."},
			[2]string{"Give it a fixed address in your router, or run sudo cavectl setup --endpoint <new address> and invite the devices again.", "Δώσε του σταθερή διεύθυνση στο router ή εκτέλεσε sudo cavectl setup --endpoint <νέα διεύθυνση> και κάλεσε ξανά τις συσκευές."}, h.Endpoints[0])
	}
	if x, ok := meets(h, f.Routes); ok {
		r.add("range", "warning", [2]string{"The network %s of this machine has addresses of the tunnel. Some of them cannot be reached.", "Το δίκτυο %s του μηχανήματος έχει διευθύνσεις της σήραγγας. Κάποιες από αυτές δεν είναι προσβάσιμες."},
			[2]string{"Give that network other addresses. Or choose another range with sudo cavectl setup --tunnel <range> and invite the devices again.", "Δώσε σε εκείνο το δίκτυο άλλες διευθύνσεις. Ή διάλεξε άλλο εύρος με sudo cavectl setup --tunnel <εύρος> και κάλεσε ξανά τις συσκευές."}, x)
	}
	for _, p := range h.Management {
		if !slices.ContainsFunc(f.Listening, func(s hostsetup.Socket) bool { return s.Port == p }) {
			r.add("ssh", "warning", [2]string{"Nothing listens on %s, which is kept open for SSH.", "Κανείς δεν ακούει στη θύρα %s, που μένει ανοιχτή για SSH."}, [2]string{"If SSH moved, run the setup again with --ssh-port.", "Αν το SSH άλλαξε θύρα, κάνε ξανά τη ρύθμιση με --ssh-port."}, p)
		}
	}
	// Look leaves loopback out, so whatever is listed can be reached.
	for _, s := range f.Listening {
		if s.Protocol == "tcp" && (s.Port.Port == gatewayhost.PanelPort || s.Port.Port == invite.ChannelPort) && (s.Program == "gatewayd" || s.Program == "") {
			r.add("exposed", "problem", [2]string{"The management service is reachable from outside on %s.", "Η υπηρεσία διαχείρισης είναι προσβάσιμη από έξω στη θύρα %s."}, [2]string{"This should never happen. Stop it with sudo systemctl stop cavevpn-gatewayd and report it.", "Αυτό δεν πρέπει να συμβαίνει ποτέ. Σταμάτησέ την με sudo systemctl stop cavevpn-gatewayd και ανάφερέ το."}, s.Port)
		}
	}
}

// meets finds a network that came after the setup and has addresses of the
// tunnel. The setup itself refuses a range that is taken.
func meets(h netstate.Host, routes []netip.Prefix) (netip.Prefix, bool) {
	for _, x := range routes {
		for _, own := range []netip.Prefix{h.Tunnel4, h.Tunnel6} {
			inside := own.Contains(x.Addr()) && x.Bits() >= own.Bits() // ours, or the address of one device
			if own.IsValid() && x.Overlaps(own) && !(inside && (x == own || x.IsSingleIP())) {
				return x, true
			}
		}
	}
	return netip.Prefix{}, false
}

var promises = map[string][2]string{
	"tunnel":   {"the exit does not answer", "η έξοδος δεν απαντά"},
	"route":    {"the path is not the intended one", "η διαδρομή δεν είναι η σωστή"},
	"resolver": {"the name service does not answer", "η υπηρεσία ονομάτων δεν απαντά"},
	"filters":  {"a filter is not in force", "κάποιο φίλτρο δεν ισχύει"},
	"ipv4":     {"IPv4 is not covered", "το IPv4 δεν καλύπτεται"},
	"ipv6":     {"IPv6 is not covered", "το IPv6 δεν καλύπτεται"},
	"address":  {"websites see another address than expected", "οι ιστοσελίδες βλέπουν άλλη διεύθυνση από την αναμενόμενη"},
}

func (c *cli) checkProfiles(ctx context.Context, r *report, h netstate.Host, client *nethelper.Client, st nethelper.Status) {
	hello, err := client.Hello(ctx)
	if err != nil {
		return
	}
	names := map[string]string{}
	var list struct{ Profiles []api.ProfileView }
	if h.Role == netstate.RoleGateway && c.api(ctx, "GET", "/v1/profiles", nil, &list) == nil {
		for _, p := range list.Profiles {
			names[p.ID] = p.Name
		}
	}
	for _, p := range hello.Policy.InUse() {
		name := names[p.ID]
		if name == "" {
			name = p.ID
		}
		i := slices.IndexFunc(st.Health, func(x nethelper.Health) bool { return x.ProfileID == p.ID })
		if i < 0 {
			r.add("profile", "unknown", [2]string{"The profile %s was not checked yet.", "Το προφίλ %s δεν ελέγχθηκε ακόμη."}, [2]string{}, printable(name))
			continue
		}
		v := combined.Evaluate(p, st.Health[i])
		if len(v.Missing) > 0 {
			var why []string
			for _, m := range v.Missing {
				why = append(why, c.tr(promises[m][0], promises[m][1]))
			}
			r.add("profile", "problem", [2]string{"The profile %s is not complete: %s.", "Το προφίλ %s δεν είναι πλήρες: %s."}, [2]string{"Its devices stay blocked instead of using a weaker path.", "Οι συσκευές του μένουν μπλοκαρισμένες αντί να πάρουν πιο αδύναμη διαδρομή."}, printable(name), strings.Join(why, ", "))
			continue
		}
		r.ok("profile", "The profile %s works.", "Το προφίλ %s λειτουργεί.", printable(name))
		if f := st.Health[i].Upstream; f.Status == "fail" {
			r.add("dns", "problem", [2]string{"The encrypted name service does not answer. Devices of %s cannot open new sites.", "Η κρυπτογραφημένη υπηρεσία ονομάτων δεν απαντά. Οι συσκευές του %s δεν ανοίγουν νέες σελίδες."}, [2]string{"Check the Internet connection and the clock. Nothing is sent unencrypted instead.", "Έλεγξε τη σύνδεση και το ρολόι. Τίποτα δεν στέλνεται χωρίς κρυπτογράφηση."}, printable(name))
		}
	}
	for _, f := range st.Filters {
		if f.State != "ready" {
			r.add("filters", "warning", [2]string{"The filter %s has no real list yet, so it cannot be switched on.", "Το φίλτρο %s δεν έχει ακόμη πραγματική λίστα, οπότε δεν ενεργοποιείται."}, [2]string{"Bring a list with: sudo cavectl filters import " + f.Category + " <file>", "Φέρε μια λίστα με: sudo cavectl filters import " + f.Category + " <αρχείο>"}, f.Category)
		}
	}
}
