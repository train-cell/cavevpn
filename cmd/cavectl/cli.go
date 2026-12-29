//go:build linux

package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/train-cell/cavevpn/internal/exitrole"
	"github.com/train-cell/cavevpn/internal/gatewayhost"
	"github.com/train-cell/cavevpn/internal/hostsetup"
	"github.com/train-cell/cavevpn/internal/nethelper"
	"github.com/train-cell/cavevpn/internal/netstate"
)

type cli struct {
	in    *bufio.Reader
	out   io.Writer
	err   io.Writer
	greek bool
	uid   int
	tty   bool
}

func newCLI() *cli {
	lang := os.Getenv("LC_ALL")
	if lang == "" {
		lang = os.Getenv("LC_MESSAGES")
	}
	if lang == "" {
		lang = os.Getenv("LANG")
	}
	_, err := unix.IoctlGetWinsize(int(os.Stdin.Fd()), unix.TIOCGWINSZ)
	return &cli{in: bufio.NewReader(os.Stdin), out: os.Stdout, err: os.Stderr, greek: strings.HasPrefix(lang, "el"), uid: os.Geteuid(), tty: err == nil}
}

var (
	errDeclined = errors.New("declined")
	errFound    = errors.New("problems found")
)

type usageError struct{ text string }

func (u usageError) Error() string { return u.text }

// tr picks the language of the reader.
func (c *cli) tr(en, el string) string {
	if c.greek {
		return el
	}
	return en
}

func (c *cli) say(en, el string, args ...any) { fmt.Fprintf(c.out, c.tr(en, el)+"\n", args...) }
func (c *cli) line()                          { fmt.Fprintln(c.out) }

// printable keeps text from files and devices from moving the cursor or
// changing what the screen already shows.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if strconv.IsPrint(r) {
			return r
		}
		return '?'
	}, s)
}

// ask waits for a clear yes. Anything else is a no.
func (c *cli) ask(en, el string, args ...any) error {
	if !c.tty {
		return usageError{c.tr("This command asks a question, and there is no terminal to answer it.", "Η εντολή κάνει μια ερώτηση και δεν υπάρχει τερματικό για απάντηση.")}
	}
	fmt.Fprintf(c.out, "%s [%s] ", fmt.Sprintf(c.tr(en, el), args...), c.tr("yes/no", "ναι/όχι"))
	s, err := c.in.ReadString('\n')
	if err != nil {
		return errDeclined
	}
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "yes", "y", "ναι", "ν", "nai":
		return nil
	}
	return errDeclined
}

// options reads the options of a command.
func (c *cli) options(name string, args []string, define func(*flag.FlagSet)) ([]string, error) {
	f := flag.NewFlagSet("cavectl "+name, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	define(f)
	// Options may come before or after the other words.
	var words []string
	for {
		if err := f.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				fmt.Fprintf(c.out, "cavectl %s\n", name)
				f.SetOutput(c.out)
				f.PrintDefaults()
				return nil, err
			}
			return nil, usageError{fmt.Sprintf("cavectl %s: %v", name, err)}
		}
		if args = f.Args(); len(args) == 0 {
			return words, nil
		}
		words, args = append(words, args[0]), args[1:]
	}
}

func (c *cli) noWords(words []string) error {
	if len(words) > 0 {
		return usageError{c.tr("Not understood: ", "Δεν αναγνωρίζεται: ") + printable(words[0])}
	}
	return nil
}

// explain turns an error into a sentence for a person.
func (c *cli) explain(err error) string {
	if p, ok := hostsetup.IsProblem(err); ok {
		if t, ok := setupProblems[p.Code]; ok {
			s := c.tr(t[0], t[1])
			if strings.Contains(s, "%s") {
				s = fmt.Sprintf(s, p.Detail)
			}
			return s
		}
		return err.Error()
	}
	switch {
	case errors.Is(err, gatewayhost.ErrNotSetUp):
		return c.tr("This machine is not set up yet. A home gateway starts with: sudo cavectl setup. An exit server starts with the command the app shows.",
			"Το μηχάνημα δεν έχει ρυθμιστεί ακόμη. Η πύλη σπιτιού ξεκινά με: sudo cavectl setup. Ο server εξόδου ξεκινά με την εντολή που δείχνει η εφαρμογή.")
	case errors.Is(err, exitrole.ErrBadKey):
		return c.tr("This is not a WireGuard public key. Copy it again from the app.", "Αυτό δεν είναι δημόσιο κλειδί WireGuard. Αντίγραψέ το ξανά από την εφαρμογή.")
	case errors.Is(err, exitrole.ErrOwnKey):
		return c.tr("This is the key of the server itself. The app shows the key of your computer.", "Αυτό είναι το κλειδί του ίδιου του server. Η εφαρμογή δείχνει το κλειδί του υπολογιστή σου.")
	case errors.Is(err, exitrole.ErrFull):
		return c.tr("No address is left. Remove a computer first.", "Δεν έμεινε ελεύθερη διεύθυνση. Αφαίρεσε πρώτα έναν υπολογιστή.")
	}
	var e *nethelper.Error
	if errors.As(err, &e) {
		if t, ok := problems[e.Code+" "+e.Detail]; ok {
			return c.tr(t[0], t[1])
		}
		if t, ok := problems[e.Code]; ok {
			return fmt.Sprintf("%s (%s)", c.tr(t[0], t[1]), strings.TrimSpace(e.Code+" "+e.Detail))
		}
		return e.Error()
	}
	return err.Error()
}

// problems are the reasons of the helper and the daemon in plain words.
var problems = map[string][2]string{
	"AGENT_UNREACHABLE":                     {"The service on this machine does not answer. sudo cavectl doctor says why.", "Η υπηρεσία στο μηχάνημα δεν απαντά. Η sudo cavectl doctor λέει τον λόγο."},
	"PERMISSION_DENIED key-revoked":         {"This key was used before and removed. For safety it never works again. Make a new key in the app.", "Αυτό το κλειδί χρησιμοποιήθηκε και αφαιρέθηκε. Για ασφάλεια δεν ξαναδουλεύει. Φτιάξε νέο κλειδί στην εφαρμογή."},
	"CONFLICT key-used":                     {"This key already belongs to another device. Every device needs its own.", "Αυτό το κλειδί ανήκει ήδη σε άλλη συσκευή. Κάθε συσκευή χρειάζεται δικό της."},
	"CONFLICT device-key":                   {"This key already belongs to another computer. Every computer needs its own.", "Αυτό το κλειδί ανήκει ήδη σε άλλον υπολογιστή. Κάθε υπολογιστής χρειάζεται δικό του."},
	"INVALID_REQUEST device-key":            {"This is not a WireGuard public key. Copy it again from the app.", "Αυτό δεν είναι δημόσιο κλειδί WireGuard. Αντίγραψέ το ξανά από την εφαρμογή."},
	"CONFLICT too-many-exits":               {"There are as many exits as this gateway can hold. Remove one first.", "Υπάρχουν ήδη όσες έξοδοι χωρούν στην πύλη. Αφαίρεσε πρώτα μία."},
	"CONFLICT rolled-back":                  {"The change did not work, so the setup before is in force again.", "Η αλλαγή δεν πέτυχε, οπότε ισχύει ξανά η προηγούμενη ρύθμιση."},
	"CONFLICT change-settled":               {"The change ended already.", "Η αλλαγή έχει ήδη τελειώσει."},
	"INVALID_REQUEST category":              {"There is no such category. Use ads, trackers, phishing or malware.", "Δεν υπάρχει τέτοια κατηγορία. Χρησιμοποίησε ads, trackers, phishing ή malware."},
	"INVALID_REQUEST format":                {"The gateway cannot read this list. It needs one name per line, or the format of a hosts file.", "Η πύλη δεν διαβάζει αυτή τη λίστα. Χρειάζεται ένα όνομα ανά γραμμή ή μορφή αρχείου hosts."},
	"INVALID_REQUEST no-address-service":    {"No service is set that shows which address websites see.", "Δεν έχει οριστεί υπηρεσία που δείχνει ποια διεύθυνση βλέπουν οι ιστοσελίδες."},
	"NOT_FOUND profile":                     {"There is no such profile.", "Δεν υπάρχει τέτοιο προφίλ."},
	"NOT_FOUND profile-not-in-use":          {"No group uses this profile, so it is not running.", "Καμία ομάδα δεν χρησιμοποιεί αυτό το προφίλ, οπότε δεν τρέχει."},
	"PROFILE_UNSUPPORTED filter-needs-list": {"A list for this filter is missing. Bring it with sudo cavectl filters import.", "Λείπει η λίστα για αυτό το φίλτρο. Φέρε την με sudo cavectl filters import."},
	"RESTORE_CONFLICT machine-not-ready":    {"Something this needs is missing on the machine. sudo cavectl doctor says what.", "Λείπει κάτι από το μηχάνημα. Η sudo cavectl doctor λέει τι."},
	"CONFLICT exit-in-use":                  {"A profile uses this exit. Choose another path for the profile first.", "Ένα προφίλ χρησιμοποιεί αυτή την έξοδο. Διάλεξε πρώτα άλλη διαδρομή για το προφίλ."},
	"BUSY exit-in-use":                      {"This exit is in use right now. Choose another path for its profile first.", "Η έξοδος χρησιμοποιείται τώρα. Διάλεξε πρώτα άλλη διαδρομή για το προφίλ της."},
	"BUSY change-waiting":                   {"A change waits for confirmation. Confirm it in the panel or undo it with sudo cavectl rollback.", "Μια αλλαγή περιμένει επιβεβαίωση. Επιβεβαίωσέ την στον πίνακα ή αναίρεσέ την με sudo cavectl rollback."},
	"NOT_FOUND device":                      {"There is no such device.", "Δεν υπάρχει τέτοια συσκευή."},
	"NOT_FOUND group":                       {"There is no such group on hold.", "Δεν υπάρχει τέτοια ομάδα σε αναμονή."},
	"NOT_FOUND change":                      {"No change waits for confirmation.", "Καμία αλλαγή δεν περιμένει επιβεβαίωση."},
	"NOT_FOUND exit":                        {"There is no such exit.", "Δεν υπάρχει τέτοια έξοδος."},
	"CONFLICT change-over":                  {"The change ended already.", "Η αλλαγή έχει ήδη τελειώσει."},
	"INVALID_REQUEST backup":                {"This file is not a backup of a gateway, or it is damaged. Nothing was changed.", "Το αρχείο δεν είναι αντίγραφο πύλης ή έχει φθαρεί. Δεν άλλαξε τίποτα."},
	"SCHEMA_UNSUPPORTED":                    {"This file comes from a newer version. Update this machine first.", "Το αρχείο προέρχεται από νεότερη έκδοση. Ενημέρωσε πρώτα αυτό το μηχάνημα."},
	"AGENT_UNREACHABLE stopping":            {"The network part of this machine is stopping. Nothing was changed. Try again in a moment.", "Το μέρος του δικτύου σε αυτό το μηχάνημα σταματά. Δεν άλλαξε τίποτα. Δοκίμασε ξανά σε λίγο."},
	"UPDATE_REJECTED":                       {"The new list is much smaller than the one in force, so the old one stays.", "Η νέα λίστα είναι πολύ μικρότερη από αυτή που ισχύει, οπότε μένει η παλιά."},
	"NO_SAFE_EXIT":                          {"The exit does not answer. The setup before stays in force.", "Η έξοδος δεν απαντά. Ισχύει η προηγούμενη ρύθμιση."},
	"DNS_UNAVAILABLE":                       {"The name service does not work. The setup before stays in force.", "Η υπηρεσία ονομάτων δεν λειτουργεί. Ισχύει η προηγούμενη ρύθμιση."},
	"STORAGE_FULL":                          {"The disk is full. Free some space and try again.", "Ο δίσκος γέμισε. Ελευθέρωσε χώρο και δοκίμασε ξανά."},
	"INVALID_REQUEST":                       {"The request is not valid.", "Το αίτημα δεν είναι έγκυρο."},
	"PERMISSION_DENIED":                     {"Not allowed.", "Δεν επιτρέπεται."},
	"CONFLICT":                              {"The present state does not allow this.", "Η τωρινή κατάσταση δεν το επιτρέπει."},
	"INTERNAL":                              {"Something failed on this machine. The journal has the details: journalctl -u cavevpn-net-helper", "Κάτι απέτυχε στο μηχάνημα. Λεπτομέρειες: journalctl -u cavevpn-net-helper"},
	"TIMEOUT":                               {"It took too long. Try again.", "Άργησε πολύ. Δοκίμασε ξανά."},
	"PERMISSION_DENIED exit":                {"Only root may do this.", "Μόνο ο root μπορεί να το κάνει."},
	"INVALID_REQUEST exit":                  {"The exit is not valid.", "Η έξοδος δεν είναι έγκυρη."},
	"CONFLICT device-in-use":                {"The device is still active. Revoke it first.", "Η συσκευή είναι ακόμη ενεργή. Απόκλεισέ την πρώτα."},
	"NOT_FOUND":                             {"There is no such thing.", "Δεν υπάρχει."},
	"BUSY":                                  {"Something else is running. Try again in a moment.", "Κάτι άλλο εκτελείται. Δοκίμασε ξανά σε λίγο."},
	"CONFLICT exit":                         {"This exit exists already.", "Αυτή η έξοδος υπάρχει ήδη."},
	"INVALID_REQUEST exit-key":              {"The private key in the file is not valid.", "Το ιδιωτικό κλειδί στο αρχείο δεν είναι έγκυρο."},
}

var setupProblems = map[string][2]string{
	"programs-missing":  {"A program is missing: %s. Install the package with apt, which brings everything it needs.", "Λείπει ένα πρόγραμμα: %s. Εγκατάστησε το πακέτο με apt, που φέρνει ό,τι χρειάζεται."},
	"other-role":        {"This machine is already set up with another role: %s. Remove that first with sudo cavectl uninstall.", "Το μηχάνημα έχει ήδη άλλον ρόλο: %s. Αφαίρεσέ τον πρώτα με sudo cavectl uninstall."},
	"no-internet":       {"No connection to the Internet was found on this machine. Connect it, or name the interface with --interface.", "Δεν βρέθηκε σύνδεση στο διαδίκτυο σε αυτό το μηχάνημα. Σύνδεσέ το ή δώσε τη διεπαφή με --interface."},
	"interface":         {"This machine has no network interface named %s.", "Το μηχάνημα δεν έχει διεπαφή δικτύου με όνομα %s."},
	"no-local-address":  {"The interface %s has no private address, so it is no home network. Choose another one with --lan-interface.", "Η διεπαφή %s δεν έχει ιδιωτική διεύθυνση, άρα δεν είναι δίκτυο σπιτιού. Διάλεξε άλλη με --lan-interface."},
	"endpoint-needed":   {"This server only knows its private address %s. Give the public one from your provider's page with --endpoint.", "Ο server γνωρίζει μόνο την ιδιωτική του διεύθυνση %s. Δώσε τη δημόσια από τη σελίδα του παρόχου σου με --endpoint."},
	"port-taken":        {"Another program already uses UDP port %s. Choose another one with --port.", "Άλλο πρόγραμμα χρησιμοποιεί ήδη τη θύρα UDP %s. Διάλεξε άλλη με --port."},
	"ssh-port-silent":   {"Nothing listens on TCP port %s, so SSH would be lost. Give the right port with --ssh-port.", "Κανείς δεν ακούει στη θύρα TCP %s, άρα θα χανόταν το SSH. Δώσε τη σωστή θύρα με --ssh-port."},
	"ssh-port-unknown":  {"You are connected over SSH, but its port could not be found. Give it with --ssh-port.", "Είσαι συνδεδεμένος με SSH, αλλά η θύρα του δεν βρέθηκε. Δώσε την με --ssh-port."},
	"range-taken":       {"The address range is already in use here: %s. Choose another one with --tunnel, for example --tunnel 10.99.7.0/24.", "Το εύρος διευθύνσεων χρησιμοποιείται ήδη εδώ: %s. Διάλεξε άλλο με --tunnel, για παράδειγμα --tunnel 10.99.7.0/24."},
	"resolver":          {"There is no name service called %s.", "Δεν υπάρχει υπηρεσία ονομάτων με όνομα %s."},
	"not-valid":         {"This setup is not valid: %s.", "Η ρύθμιση δεν είναι έγκυρη: %s."},
	"already-waiting":   {"A setup already waits for confirmation. Keep it with the confirm command from a new SSH connection, or go back with sudo cavectl undo.", "Μια ρύθμιση περιμένει ήδη επιβεβαίωση. Κράτησέ την με την εντολή confirm από νέα σύνδεση SSH ή γύρισε πίσω με sudo cavectl undo."},
	"changed-meanwhile": {"The setup of this machine changed while this command was running, for example because the time to confirm ran out. Nothing was done. Run the command again.", "Η ρύθμιση του μηχανήματος άλλαξε όσο εκτελούνταν η εντολή, για παράδειγμα επειδή τελείωσε ο χρόνος επιβεβαίωσης. Δεν έγινε τίποτα. Εκτέλεσέ την ξανά."},
	"nothing-waits":     {"No setup waits for confirmation. Either it was confirmed, or the time ran out and the machine went back.", "Καμία ρύθμιση δεν περιμένει επιβεβαίωση. Είτε επιβεβαιώθηκε είτε τελείωσε ο χρόνος και το μηχάνημα γύρισε πίσω."},
	"restarted":         {"The machine restarted before the confirmation, so it went back. Run the setup again.", "Το μηχάνημα επανεκκίνησε πριν από την επιβεβαίωση, οπότε γύρισε πίσω. Κάνε ξανά τη ρύθμιση."},
	"needs-ssh":         {"The setup was made over SSH. Confirm it from a new SSH connection, because that proves you can still get in.", "Η ρύθμιση έγινε μέσω SSH. Επιβεβαίωσέ την από νέα σύνδεση SSH, γιατί έτσι αποδεικνύεται ότι μπορείς ακόμη να μπεις."},
	"same-session":      {"This connection is older than the change and proves nothing. Leave it open, open a new SSH connection, and confirm there. A session inside tmux or screen, or one that shares an old connection, does not count.", "Αυτή η σύνδεση είναι παλιότερη από την αλλαγή και δεν αποδεικνύει κάτι. Άφησέ την ανοιχτή, άνοιξε νέα σύνδεση SSH και επιβεβαίωσε εκεί. Συνεδρία μέσα σε tmux ή screen, ή που μοιράζεται παλιά σύνδεση, δεν μετρά."},
}

// file is a place for a result, chosen before any work starts.
type file struct {
	path    string
	replace bool
}

// place checks where a file will go and asks before replacing one.
func (c *cli) place(out, name string, quiet bool) (file, error) {
	if out == "" {
		out = name
	}
	path, err := filepath.Abs(out)
	if err != nil {
		return file{}, err
	}
	i, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		if d, err := os.Stat(filepath.Dir(path)); err != nil || !d.IsDir() {
			return file{}, usageError{c.tr("This folder does not exist: ", "Ο φάκελος δεν υπάρχει: ") + filepath.Dir(path)}
		}
		return file{path: path}, nil
	}
	if err != nil {
		return file{}, err
	}
	if !i.Mode().IsRegular() || quiet {
		return file{}, usageError{fmt.Sprintf(c.tr("%s exists already. Choose another path with --out.", "Το %s υπάρχει ήδη. Διάλεξε άλλη διαδρομή με --out."), path)}
	}
	return file{path, true}, c.ask("%s exists already. Replace it?", "Το %s υπάρχει ήδη. Να αντικατασταθεί;", path)
}

// write creates the file for the person who called sudo. It never follows a
// link, because the folder may belong to somebody else than root.
func (f file) write(b []byte) error {
	if f.replace {
		if err := os.Remove(f.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	h, err := os.OpenFile(f.path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	uid, err1 := strconv.Atoi(os.Getenv("SUDO_UID"))
	gid, err2 := strconv.Atoi(os.Getenv("SUDO_GID"))
	if err1 == nil && err2 == nil && uid > 0 {
		err = h.Chown(uid, gid)
	}
	if err == nil {
		_, err = h.Write(b)
	}
	return errors.Join(err, h.Chmod(0o600), h.Close())
}

// host loads the setup and checks the role.
func (c *cli) host(role netstate.Role) (netstate.Host, error) {
	h, err := gatewayhost.LoadHost(gatewayhost.HostFile)
	if err != nil {
		return h, err
	}
	if role != "" && h.Role != role {
		if h.Role == netstate.RoleExit {
			return h, usageError{c.tr("This machine is an exit server. Its commands start with: cavectl exit", "Το μηχάνημα είναι server εξόδου. Οι εντολές του αρχίζουν με: cavectl exit")}
		}
		return h, usageError{c.tr("This machine is a home gateway, not an exit server.", "Το μηχάνημα είναι πύλη σπιτιού, όχι server εξόδου.")}
	}
	return h, nil
}
