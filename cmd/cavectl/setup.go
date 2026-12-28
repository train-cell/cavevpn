//go:build linux

package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/train-cell/cavevpn/internal/exitrole"
	"github.com/train-cell/cavevpn/internal/gatewayhost"
	"github.com/train-cell/cavevpn/internal/gatewaystore"
	"github.com/train-cell/cavevpn/internal/hostsetup"
	"github.com/train-cell/cavevpn/internal/invite"
	"github.com/train-cell/cavevpn/internal/nethelper"
	"github.com/train-cell/cavevpn/internal/netstate"
)

// wishes are the options that both roles share.
type wishes struct {
	hostsetup.Options
	dry, yes, rules bool
	within          time.Duration
}

func (w *wishes) define(f *flag.FlagSet) {
	f.BoolVar(&w.dry, "dry-run", false, "show the plan and change nothing")
	f.BoolVar(&w.rules, "show-rules", false, "also print the exact firewall rules")
	f.StringVar(&w.Name, "name", "", "name of this machine in the app")
	f.StringVar(&w.Interface, "interface", "", "network interface towards the Internet")
	f.DurationVar(&w.within, "confirm-within", 5*time.Minute, "how long the machine waits for the confirmation before it goes back")
	f.BoolVar(&w.Shared, "shared", false, "leave the rest of this machine's firewall alone, for a machine with other jobs")
	f.StringVar(&w.ResolverID, "resolver", "", "encrypted name service: quad9-secured, mullvad-dns or cloudflare-1111")
	port := func(to *uint16) func(string) error {
		return func(s string) error {
			n, err := strconv.ParseUint(s, 10, 16)
			if err != nil || n == 0 {
				return errors.New("needs a port number")
			}
			*to = uint16(n)
			return nil
		}
	}
	f.Func("port", "UDP port for WireGuard (default 51820)", port(&w.Port))
	f.Func("ssh-port", "TCP port of SSH, when it is not found by itself", port(&w.SSHPort))
	f.Func("endpoint", "address your devices dial, when it is not found by itself", address(&w.Endpoint))
	f.Func("keep", "a service that stays reachable, such as tcp/443. May be repeated", func(s string) error {
		proto, num, _ := strings.Cut(s, "/")
		n, err := strconv.ParseUint(num, 10, 16)
		if err != nil || n == 0 || proto != "tcp" && proto != "udp" {
			return errors.New("needs a form like tcp/443")
		}
		w.Keep = append(w.Keep, netstate.Port{Protocol: proto, Port: uint16(n)})
		return nil
	})
	f.Func("tunnel", "IPv4 range inside the tunnel, such as 10.99.7.0/24", func(s string) (err error) { w.Tunnel4, err = netip.ParsePrefix(s); return err })
	f.Func("resolver-file", "file that describes your own encrypted name service", func(s string) error {
		b, err := os.ReadFile(s)
		if err != nil {
			return err
		}
		w.Resolver = &netstate.Upstream{}
		return gatewaystore.Strict(b, w.Resolver)
	})
}

func address(to *netip.Addr) func(string) error {
	return func(s string) (err error) { *to, err = netip.ParseAddr(s); return err }
}

func (w *wishes) check(c *cli) error {
	if w.within < 30*time.Second || w.within > time.Hour {
		return usageError{c.tr("--confirm-within has to be between 30s and 1h.", "Το --confirm-within πρέπει να είναι από 30s έως 1h.")}
	}
	return nil
}

// plan looks at the machine and works out what would change.
func (c *cli) plan(w *wishes) (hostsetup.Plan, hostsetup.Facts, *netstate.Host, error) {
	var before *netstate.Host
	h, err := gatewayhost.LoadHost(gatewayhost.HostFile)
	if err == nil {
		before = &h
	} else if !errors.Is(err, gatewayhost.ErrNotSetUp) {
		return hostsetup.Plan{}, hostsetup.Facts{}, nil, err
	}
	f, err := hostsetup.Look()
	if err != nil {
		return hostsetup.Plan{}, f, before, err
	}
	if before == nil {
		w.Last = hostsetup.Last()
	}
	p, err := hostsetup.Make(f, w.Options, before)
	return p, f, before, err
}

var planNotes = map[string][2]string{
	"one-interface":                  {"The machine has one network connection. Devices enter and leave through it.", "Το μηχάνημα έχει μία σύνδεση δικτύου. Οι συσκευές μπαίνουν και βγαίνουν από αυτήν."},
	"no-ipv6":                        {"The machine has no IPv6 to the Internet. IPv6 of your devices is refused instead of leaking.", "Το μηχάνημα δεν έχει IPv6 προς το διαδίκτυο. Το IPv6 των συσκευών σου απορρίπτεται, δεν διαρρέει."},
	"no-ipv4":                        {"The machine has no IPv4 to the Internet. IPv4 of your devices is refused.", "Το μηχάνημα δεν έχει IPv4 προς το διαδίκτυο. Το IPv4 των συσκευών σου απορρίπτεται."},
	"egress-unknown":                 {"The machine cannot tell which public address websites will see, so the app will ask you to confirm the first one it observes. You can declare it with --egress-v4 and --egress-v6.", "Το μηχάνημα δεν γνωρίζει ποια δημόσια διεύθυνση θα βλέπουν οι ιστοσελίδες, οπότε η εφαρμογή θα σου ζητήσει να επιβεβαιώσεις την πρώτη που θα δει. Μπορείς να τη δηλώσεις με --egress-v4 και --egress-v6."},
	"no-ssh":                         {"No SSH service was found. After this you reach the machine only on its own console.", "Δεν βρέθηκε υπηρεσία SSH. Μετά από αυτό έχεις πρόσβαση μόνο από την κονσόλα του μηχανήματος."},
	"this-session-uses-another-port": {"Warning: this session uses another SSH port than the one you gave. New connections to the present port will be refused.", "Προσοχή: αυτή η συνεδρία χρησιμοποιεί άλλη θύρα SSH από αυτή που έδωσες. Νέες συνδέσεις στην τωρινή θύρα θα απορρίπτονται."},
	"devices-join-again":             {"Another network uses the earlier address range now. Every device has to join again.", "Άλλο δίκτυο χρησιμοποιεί τώρα την προηγούμενη περιοχή διευθύνσεων. Κάθε συσκευή πρέπει να συνδεθεί από την αρχή."},
	"kept-port-is-silent":            {"Nothing listens right now on a port you want to keep open.", "Κανείς δεν ακούει τώρα σε μια θύρα που θέλεις να μείνει ανοιχτή."},
	"shared":                         {"Only traffic of this project is filtered. The other services of this machine stay as they are.", "Φιλτράρεται μόνο η κίνηση αυτού του έργου. Οι άλλες υπηρεσίες του μηχανήματος μένουν όπως είναι."},
}

func (c *cli) showPlan(p hostsetup.Plan) {
	h := p.Host
	row := func(en, el, format string, a ...any) {
		fmt.Fprintf(c.out, "  %-28s %s\n", c.tr(en, el), fmt.Sprintf(format, a...))
	}
	if h.Role == netstate.RoleExit {
		c.say("This machine becomes your exit server.", "Το μηχάνημα γίνεται ο server εξόδου σου.")
	} else {
		c.say("This machine becomes your home gateway.", "Το μηχάνημα γίνεται η πύλη του σπιτιού σου.")
	}
	c.line()
	row("Name", "Όνομα", "%s", h.Name)
	row("Internet through", "Διαδίκτυο μέσω", "%s", h.WANIface)
	if h.Role == netstate.RoleGateway {
		row("Home network on", "Δίκτυο σπιτιού στο", "%s", h.LANIface)
	}
	for _, a := range h.Endpoints {
		row("Your devices dial", "Οι συσκευές σου καλούν", "%s", netip.AddrPortFrom(a, h.ListenPort))
	}
	for _, a := range []netip.Addr{h.Public4, h.Public6} {
		if a.IsValid() {
			row("Websites will see", "Οι ιστοσελίδες θα βλέπουν", "%s", a)
		}
	}
	row("Addresses in the tunnel", "Διευθύνσεις στη σήραγγα", "%s, %s", h.Tunnel4, h.Tunnel6)
	row("Names answered through", "Ονόματα μέσω", "%s", h.Upstream.TLSName)
	c.line()
	for _, x := range p.Opens {
		row("Opens", "Ανοίγει", "%s  WireGuard", x)
	}
	for _, x := range p.Stays {
		what := ""
		for _, m := range h.Management {
			if m == x {
				what = "SSH"
			}
		}
		row("Stays reachable", "Μένει προσβάσιμο", "%s  %s", x, what)
	}
	for _, x := range p.Closes {
		name := printable(x.Program)
		if name == "" {
			name = "?"
		}
		row("Closes for others", "Κλείνει για άλλους", "%s  %s", x.Port, name)
	}
	if len(p.Closes) > 0 {
		c.say("  To keep one of these reachable, add for example: --keep %s", "  Για να μείνει κάποιο από αυτά προσβάσιμο, πρόσθεσε για παράδειγμα: --keep %s", p.Closes[0].Port)
	}
	c.line()
	c.say("  Turned on until you uninstall: forwarding between networks.", "  Ενεργοποιείται μέχρι την απεγκατάσταση: προώθηση ανάμεσα στα δίκτυα.")
	c.say("  Added: the WireGuard interface %s, the firewall table %s, own name resolvers.", "  Προστίθενται: η διεπαφή WireGuard %s, ο πίνακας firewall %s, δικοί μας resolver ονομάτων.", netstate.TunnelLink, netstate.Table)
	c.say("  Not touched: other firewall tables, other VPNs, the DNS of this machine.", "  Δεν αγγίζονται: άλλοι πίνακες firewall, άλλα VPN, το DNS του μηχανήματος.")
	for _, n := range p.Notes {
		if t, ok := planNotes[n]; ok {
			fmt.Fprintln(c.out, "  "+c.tr(t[0], t[1]))
		}
	}
	c.line()
}

// tryRules lets the kernel check the exact rules without loading them.
func (c *cli) tryRules(ctx context.Context, h netstate.Host, show bool) error {
	v := netstate.View{Host: h, Policy: netstate.DefaultPolicy(h.Role, nil)}
	text := v.Main()
	if show {
		fmt.Fprintln(c.out, text)
	}
	n := exec.CommandContext(ctx, "nft", "--check", "--file", "-")
	n.Stdin = strings.NewReader(text)
	var said bytes.Buffer
	n.Stderr = &said
	if err := n.Run(); err != nil {
		return fmt.Errorf("%s: %s", c.tr("this kernel does not accept the firewall rules", "ο πυρήνας δεν δέχεται τους κανόνες firewall"), printable(strings.TrimSpace(said.String())))
	}
	return nil
}

func (c *cli) setupGateway(ctx context.Context, args []string) error {
	w := wishes{Options: hostsetup.Options{Role: netstate.RoleGateway}}
	words, err := c.options("setup", args, func(f *flag.FlagSet) {
		w.define(f)
		f.BoolVar(&w.yes, "yes", false, "do not ask, for scripts")
		f.StringVar(&w.LAN, "lan-interface", "", "network interface towards your home, when it is another one")
	})
	if err := errors.Join(err, w.check(c), c.noWords(words)); err != nil {
		return err
	}
	p, facts, before, err := c.plan(&w)
	if err != nil {
		return err
	}
	c.showPlan(p)
	if err := c.tryRules(ctx, p.Host, w.rules); err != nil {
		return err
	}
	if w.dry {
		c.say("This was only a preview. The kernel accepts the rules, and nothing was changed.", "Αυτή ήταν μόνο προεπισκόπηση. Ο πυρήνας δέχεται τους κανόνες και δεν άλλαξε τίποτα.")
		return nil
	}
	if p.Changes {
		if !w.yes {
			if err := c.ask("Set this machine up like this?", "Να ρυθμιστεί έτσι το μηχάνημα;"); err != nil {
				return err
			}
		}
		if err := hostsetup.Apply(ctx, p, facts, before, w.within); err != nil {
			return err
		}
		if facts.SSH == nil {
			// Whoever sits at the machine cannot lock themselves out of it.
			if err := hostsetup.Confirm(ctx); err != nil {
				return err
			}
			c.say("The gateway runs and starts with the machine.", "Η πύλη λειτουργεί και ξεκινά μαζί με το μηχάνημα.")
		} else {
			c.sayConfirm("sudo cavectl confirm", w.within)
		}
	} else {
		c.say("The machine is set up like this already.", "Το μηχάνημα είναι ήδη ρυθμισμένο έτσι.")
	}
	c.line()
	return c.showCode(ctx, false)
}

func (c *cli) sayConfirm(command string, within time.Duration) {
	c.say("It works. Now prove that you can still get in:", "Λειτουργεί. Τώρα απόδειξε ότι μπορείς ακόμη να μπεις:")
	c.say("  1. Leave this window open.", "  1. Άφησε αυτό το παράθυρο ανοιχτό.")
	c.say("  2. Open a new SSH connection to this machine.", "  2. Άνοιξε νέα σύνδεση SSH προς αυτό το μηχάνημα.")
	c.say("  3. Run there: %s", "  3. Εκτέλεσε εκεί: %s", command)
	c.say("Without this the machine goes back to its earlier state in %s.", "Χωρίς αυτό το μηχάνημα γυρίζει στην προηγούμενη κατάσταση σε %s.", c.span(within))
}

func (c *cli) span(d time.Duration) string {
	if m := int(d.Minutes()); d%time.Minute == 0 {
		if m == 1 {
			return c.tr("1 minute", "1 λεπτό")
		}
		return fmt.Sprintf(c.tr("%d minutes", "%d λεπτά"), m)
	}
	return fmt.Sprintf(c.tr("%d seconds", "%d δευτερόλεπτα"), int(d.Seconds()))
}

// showCode prints how to open the panel. The code is a secret for a quarter of
// an hour, so it goes to the screen and nowhere else.
func (c *cli) showCode(ctx context.Context, force bool) error {
	var id struct {
		Code  string `json:"code"`
		State string `json:"state"`
	}
	if err := c.patient(ctx, "GET", "/v1/identity", &id); err != nil {
		return err
	}
	if id.State == "ready" && !force {
		c.say("The admin panel is set up. If you lost the password, run: sudo cavectl recover", "Ο πίνακας διαχείρισης είναι έτοιμος. Αν έχασες τον κωδικό, εκτέλεσε: sudo cavectl recover")
		return nil
	}
	var o struct {
		Code    string `json:"code"`
		Minutes int    `json:"minutes"`
	}
	if err := c.api(ctx, "POST", "/v1/console/code", nil, &o); err != nil {
		return err
	}
	c.say("One-time code, valid for %d minutes:", "Κωδικός μίας χρήσης, ισχύει για %d λεπτά:", o.Minutes)
	fmt.Fprintf(c.out, "\n    %s\n\n", o.Code)
	c.say("Gateway code, to compare in the panel and in the app:", "Κωδικός πύλης, για σύγκριση στον πίνακα και στην εφαρμογή:")
	fmt.Fprintf(c.out, "\n    %s\n\n", id.Code)
	c.say("Open the panel on this machine at http://localhost:%d", "Άνοιξε τον πίνακα σε αυτό το μηχάνημα στο http://localhost:%d", gatewayhost.PanelPort)
	c.say("From another computer, first open an SSH tunnel and use the same address there:", "Από άλλον υπολογιστή άνοιξε πρώτα ένα SSH tunnel και χρησιμοποίησε εκεί την ίδια διεύθυνση:")
	fmt.Fprintf(c.out, "\n    ssh -L %d:localhost:%d %s\n\n", gatewayhost.PanelPort, gatewayhost.PanelPort, c.tr("<user>@<this machine>", "<χρήστης>@<αυτό το μηχάνημα>"))
	return nil
}

func (c *cli) recover(ctx context.Context, args []string) error {
	words, err := c.options("recover", args, func(*flag.FlagSet) {})
	if err := errors.Join(err, c.noWords(words)); err != nil {
		return err
	}
	if _, err := c.host(netstate.RoleGateway); err != nil {
		return err
	}
	c.say("Everybody who is signed in to the panel will be signed out.", "Όποιος είναι συνδεδεμένος στον πίνακα θα αποσυνδεθεί.")
	return c.showCode(ctx, true)
}

func (c *cli) confirmSetup(ctx context.Context, args []string) error {
	words, err := c.options("confirm", args, func(*flag.FlagSet) {})
	if err := errors.Join(err, c.noWords(words)); err != nil {
		return err
	}
	if err := hostsetup.Confirm(ctx); err != nil {
		return err
	}
	c.say("Confirmed. The setup stays and starts with the machine.", "Επιβεβαιώθηκε. Η ρύθμιση μένει και ξεκινά μαζί με το μηχάνημα.")
	return nil
}

func (c *cli) undoSetup(ctx context.Context, args []string) error {
	words, err := c.options("undo", args, func(*flag.FlagSet) {})
	if err := errors.Join(err, c.noWords(words)); err != nil {
		return err
	}
	if err := hostsetup.Undo(ctx); err != nil {
		return err
	}
	c.say("The machine is back in its earlier state.", "Το μηχάνημα γύρισε στην προηγούμενη κατάσταση.")
	return nil
}

func (c *cli) automaticUndo(ctx context.Context, args []string) error {
	if c.uid != 0 {
		return usageError{"needs root"}
	}
	if len(args) == 1 && args[0] == "--after-boot" {
		return hostsetup.AfterBoot()
	}
	err := hostsetup.Undo(ctx)
	if p, ok := hostsetup.IsProblem(err); ok && p.Code == "nothing-waits" {
		return nil
	}
	return err
}

func (c *cli) previewSetup(ctx context.Context, args []string) error {
	h, err := gatewayhost.LoadHost(gatewayhost.HostFile)
	if err == nil && h.Role == netstate.RoleExit {
		w := wishes{Options: hostsetup.Options{Role: netstate.RoleExit}}
		p, _, _, err := c.plan(&w)
		if err != nil {
			return err
		}
		c.showPlan(p)
		return c.tryRules(ctx, p.Host, false)
	}
	return c.setupGateway(ctx, append(args, "--dry-run"))
}

func (c *cli) exitInit(ctx context.Context, args []string) error {
	w := wishes{Options: hostsetup.Options{Role: netstate.RoleExit}}
	var d deviceWish
	words, err := c.options("exit init", args, func(f *flag.FlagSet) {
		w.define(f)
		d.define(f)
		f.Func("egress-v4", "public IPv4 address websites see, when the server cannot know it", address(&w.Egress4))
		f.Func("egress-v6", "public IPv6 address websites see, when the server cannot know it", address(&w.Egress6))
	})
	if err := errors.Join(err, w.check(c), c.noWords(words)); err != nil {
		return err
	}
	if !w.dry {
		if err := d.check(c); err != nil {
			return err
		}
	} else if d.key != "" {
		if _, err := netstate.ParseKey(d.key); err != nil {
			return exitrole.ErrBadKey
		}
	}
	p, facts, before, err := c.plan(&w)
	if err != nil {
		return err
	}
	c.showPlan(p)
	if err := c.tryRules(ctx, p.Host, w.rules); err != nil {
		return err
	}
	if w.dry {
		if d.key != "" {
			c.say("First computer: %s", "Πρώτος υπολογιστής: %s", netstate.KeyCode(d.key))
		}
		c.say("This was only a preview. The kernel accepts the rules, and nothing was changed.", "Αυτή ήταν μόνο προεπισκόπηση. Ο πυρήνας δέχεται τους κανόνες και δεν άλλαξε τίποτα.")
		return nil
	}
	to, err := d.agree(c)
	if err != nil {
		return err
	}
	if p.Changes {
		if !d.yes {
			if err := c.ask("Set this server up like this?", "Να ρυθμιστεί έτσι ο server;"); err != nil {
				return err
			}
		}
		if err := hostsetup.Apply(ctx, p, facts, before, w.within); err != nil {
			return err
		}
	} else if err := hostsetup.Ready(ctx, 20*time.Second); err != nil {
		return err
	}
	if err := c.enroll(ctx, p.Host, d, to); err != nil {
		return err
	}
	if p.Changes {
		c.line()
		c.sayConfirm("sudo cavectl exit confirm", w.within)
	}
	return nil
}

// deviceWish is a computer to add.
type deviceWish struct {
	key, label, expect, out string
	yes                     bool
}

func (d *deviceWish) define(f *flag.FlagSet) {
	f.StringVar(&d.key, "device-key", "", "public key of your computer, as the app shows it")
	f.StringVar(&d.label, "label", "", "name of the computer in the list of this server")
	f.StringVar(&d.out, "out", "", "where to write the file for the app (default cavevpn-exit.json here)")
	f.BoolVar(&d.yes, "yes", false, "do not ask, for scripts. Needs --expect-fingerprint")
	f.StringVar(&d.expect, "expect-fingerprint", "", "fingerprint the app shows for the key")
}

func (d *deviceWish) check(c *cli) error {
	switch {
	case d.key == "":
		return usageError{c.tr("The key of your computer is missing. The app shows the whole command when you add an exit.", "Λείπει το κλειδί του υπολογιστή σου. Η εφαρμογή δείχνει όλη την εντολή όταν προσθέτεις έξοδο.")}
	case d.yes && d.expect == "":
		return usageError{c.tr("--yes needs --expect-fingerprint with the text the app shows, so that no wrong key is accepted unseen.", "Το --yes χρειάζεται και --expect-fingerprint με το κείμενο που δείχνει η εφαρμογή, για να μη γίνει δεκτό λάθος κλειδί.")}
	case d.label != "" && !invite.ValidName(d.label):
		return usageError{c.tr("The name has to be one line of up to 64 characters.", "Το όνομα πρέπει να είναι μία γραμμή έως 64 χαρακτήρες.")}
	}
	if _, err := netstate.ParseKey(d.key); err != nil {
		return exitrole.ErrBadKey
	}
	return nil
}

// agree lets the person compare the key before anything is written.
func (d *deviceWish) agree(c *cli) (file, error) {
	code := netstate.KeyCode(d.key)
	c.say("Fingerprint of your computer's key:", "Αποτύπωμα του κλειδιού του υπολογιστή σου:")
	fmt.Fprintf(c.out, "\n    %s\n\n", code)
	if d.expect != "" {
		if !netstate.SameCode(code, d.expect) {
			return file{}, usageError{c.tr("This is not the fingerprint you expected. Nothing was changed.", "Δεν είναι το αποτύπωμα που περίμενες. Δεν άλλαξε τίποτα.")}
		}
	} else if err := c.ask("Does the app show exactly the same?", "Δείχνει η εφαρμογή ακριβώς το ίδιο;"); err != nil {
		return file{}, err
	}
	return c.place(d.out, "cavevpn-exit.json", d.yes)
}

const rosterFile = gatewayhost.ConfigDir + "/devices.json"

func (c *cli) enroll(ctx context.Context, h netstate.Host, d deviceWish, to file) error {
	helper := nethelper.NewClient(nethelper.Socket)
	defer helper.Close()
	hello, err := helper.Hello(ctx)
	if err != nil {
		return err
	}
	r, err := exitrole.Load(rosterFile)
	if err != nil {
		return err
	}
	dev, err := r.Add(h, hello.PublicKey, d.key, d.label, time.Now())
	if err != nil {
		return err
	}
	if err := helper.PutPeer(ctx, nethelper.PeerArgs{Peer: dev.Peer(h)}); err != nil {
		return err
	}
	if err := r.Save(rosterFile); err != nil {
		_ = helper.RemovePeer(ctx, dev.ID) // nobody would know about it
		return err
	}
	f, err := hostsetup.Look()
	if err != nil {
		return err
	}
	b, err := dev.File(h, hello.PublicKey, f.Source4.IsValid(), f.Source6.IsValid()).Encode()
	if err != nil {
		return err
	}
	if err := to.write(b); err != nil {
		return err
	}
	c.say("The computer may use this server.", "Ο υπολογιστής μπορεί να χρησιμοποιεί αυτόν τον server.")
	c.say("File for the app: %s", "Αρχείο για την εφαρμογή: %s", to.path)
	c.say("It holds no private key. Copy it to your computer and open it in the app, for example with:", "Δεν περιέχει ιδιωτικό κλειδί. Αντίγραψέ το στον υπολογιστή σου και άνοιξέ το στην εφαρμογή, για παράδειγμα με:")
	fmt.Fprintf(c.out, "\n    scp %s@%s:%s .\n\n", c.tr("<user>", "<χρήστης>"), h.Endpoints[0], to.path)
	c.say("The app shows this server's fingerprint. It has to be: %s", "Η εφαρμογή δείχνει το αποτύπωμα του server. Πρέπει να είναι: %s", netstate.KeyCode(hello.PublicKey))
	return nil
}

func (c *cli) exitAdd(ctx context.Context, args []string) error {
	var d deviceWish
	words, err := c.options("exit add", args, d.define)
	if err := errors.Join(err, c.noWords(words)); err != nil {
		return err
	}
	if err := d.check(c); err != nil {
		return err
	}
	h, err := c.host(netstate.RoleExit)
	if err != nil {
		return err
	}
	to, err := d.agree(c)
	if err != nil {
		return err
	}
	return c.enroll(ctx, h, d, to)
}

func (c *cli) exitList(ctx context.Context, args []string) error {
	words, err := c.options("exit list", args, func(*flag.FlagSet) {})
	if err := errors.Join(err, c.noWords(words)); err != nil {
		return err
	}
	if _, err := c.host(netstate.RoleExit); err != nil {
		return err
	}
	r, err := exitrole.Load(rosterFile)
	if err != nil {
		return err
	}
	if len(r.Devices) == 0 {
		c.say("No computer uses this server yet.", "Κανένας υπολογιστής δεν χρησιμοποιεί ακόμη αυτόν τον server.")
		return nil
	}
	helper := nethelper.NewClient(nethelper.Socket)
	defer helper.Close()
	st, serr := helper.Status(ctx)
	seen := map[string]nethelper.PeerStatus{}
	for _, p := range st.Peers {
		seen[p.ID] = p
	}
	fmt.Fprintf(c.out, "%-24s %-30s %-12s %s\n", c.tr("Computer", "Υπολογιστής"), c.tr("Fingerprint", "Αποτύπωμα"), c.tr("Added", "Προσθήκη"), c.tr("Last connection", "Τελευταία σύνδεση"))
	for _, d := range r.Devices {
		last := c.tr("never", "ποτέ")
		p, ok := seen[d.ID]
		switch {
		case serr != nil:
			last = c.tr("unknown, the service does not answer", "άγνωστη, η υπηρεσία δεν απαντά")
		case !ok || !p.InKernel:
			last = c.tr("not in force, run sudo cavectl repair", "δεν ισχύει, εκτέλεσε sudo cavectl repair")
		case !p.LastHandshake.IsZero():
			last = c.ago(st.At.Sub(p.LastHandshake))
		}
		fmt.Fprintf(c.out, "%-24s %-30s %-12s %s\n", printable(d.Label), d.Code(), d.CreatedAt.Format("2006-01-02"), last)
	}
	return nil
}

func (c *cli) ago(d time.Duration) string {
	switch {
	case d < 3*time.Minute:
		return c.tr("now", "τώρα")
	case d < 2*time.Hour:
		return fmt.Sprintf(c.tr("%d minutes ago", "πριν από %d λεπτά"), int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf(c.tr("%d hours ago", "πριν από %d ώρες"), int(d.Hours()))
	}
	return fmt.Sprintf(c.tr("%d days ago", "πριν από %d ημέρες"), int(d.Hours()/24))
}

func (c *cli) exitRemove(ctx context.Context, args []string) error {
	var code string
	var yes bool
	words, err := c.options("exit remove", args, func(f *flag.FlagSet) {
		f.StringVar(&code, "device", "", "fingerprint of the computer, from cavectl exit list")
		f.BoolVar(&yes, "yes", false, "do not ask, for scripts")
	})
	if err != nil {
		return err
	}
	// Shells split a fingerprint that was typed with spaces.
	code += strings.Join(words, "")
	if _, err := c.host(netstate.RoleExit); err != nil {
		return err
	}
	r, err := exitrole.Load(rosterFile)
	if err != nil {
		return err
	}
	d, ok := r.Find(code)
	if !ok {
		return usageError{c.tr("No computer has this fingerprint. sudo cavectl exit list shows them.", "Κανένας υπολογιστής δεν έχει αυτό το αποτύπωμα. Η sudo cavectl exit list τους δείχνει.")}
	}
	name := printable(d.Label)
	if name == "" {
		name = d.Code()
	}
	if !yes {
		if err := c.ask("Remove %s? Its connections end now, and its key never works here again.", "Να αφαιρεθεί το %s; Οι συνδέσεις του κλείνουν τώρα και το κλειδί του δεν ξαναδουλεύει εδώ.", name); err != nil {
			return err
		}
	}
	helper := nethelper.NewClient(nethelper.Socket)
	defer helper.Close()
	if err := helper.RevokePeer(ctx, d.ID); err != nil && nethelper.Code(err) != "NOT_FOUND" {
		return err
	}
	r.Remove(d.ID)
	if err := r.Save(rosterFile); err != nil {
		return err
	}
	c.say("Removed.", "Αφαιρέθηκε.")
	return nil
}

func (c *cli) uninstall(ctx context.Context, args []string) error {
	var keep, yes bool
	words, err := c.options("uninstall", args, func(f *flag.FlagSet) {
		f.BoolVar(&keep, "keep-data", false, "keep keys, devices and settings for a later setup")
		f.BoolVar(&yes, "yes", false, "do not ask, for scripts")
	})
	if err := errors.Join(err, c.noWords(words)); err != nil {
		return err
	}
	c.say("This turns the tunnel off and removes its interface, routes, firewall table and resolvers. Settings of the machine return to what they were.", "Αυτό κλείνει τη σήραγγα και αφαιρεί τη διεπαφή, τις διαδρομές, τον πίνακα firewall και τους resolver της. Οι ρυθμίσεις του μηχανήματος γυρίζουν όπως ήταν.")
	if !keep {
		c.say("It also deletes for good:", "Διαγράφει επίσης οριστικά:")
		for _, d := range hostsetup.Folders() {
			if _, err := os.Stat(d); err == nil {
				fmt.Fprintln(c.out, "  "+d)
			}
		}
		c.say("With them go the keys and the list of devices. sudo cavectl backup keeps a copy without private keys.", "Μαζί χάνονται τα κλειδιά και η λίστα των συσκευών. Η sudo cavectl backup κρατά αντίγραφο χωρίς ιδιωτικά κλειδιά.")
	}
	if !yes {
		if err := c.ask("Continue?", "Να συνεχίσω;"); err != nil {
			return err
		}
	}
	if err := hostsetup.Uninstall(ctx, keep); err != nil {
		return err
	}
	c.say("Done. The programs themselves are removed with: sudo apt remove cavevpn-gateway", "Έγινε. Τα ίδια τα προγράμματα αφαιρούνται με: sudo apt remove cavevpn-gateway")
	return nil
}
