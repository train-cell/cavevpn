//go:build linux

// Command cavectl sets up, checks and repairs a home gateway or an exit server
// on the machine itself. It keeps working when the tunnel, the admin panel or
// the whole network is down. Secrets are read from files or typed in, and are
// never accepted as arguments.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/train-cell/cavevpn/internal/crash"
	"github.com/train-cell/cavevpn/internal/gatewayhost"
)

type command struct {
	name string
	args string
	en   string
	el   string
	run  func(*cli, context.Context, []string) error
}

var gatewayCommands = []command{
	{"setup", "[--dry-run]", "Make this machine a home gateway", "Κάνε αυτό το μηχάνημα πύλη του σπιτιού", (*cli).setupGateway},
	{"confirm", "", "Keep a setup that was made over SSH", "Κράτησε μια ρύθμιση που έγινε μέσω SSH", (*cli).confirmSetup},
	{"devices", "", "List the devices of this gateway", "Δείξε τις συσκευές αυτής της πύλης", (*cli).devices},
	{"revoke", "<name, code or id>", "End a device for good", "Απόκλεισε οριστικά μια συσκευή", (*cli).revoke},
	{"recover", "", "Get a one-time code for a new password", "Πάρε κωδικό μίας χρήσης για νέο κωδικό πρόσβασης", (*cli).recover},
	{"rollback", "", "Undo the change that waits for confirmation", "Αναίρεσε την αλλαγή που περιμένει επιβεβαίωση", (*cli).rollback},
	{"reopen", "<group>", "Let a held group use the network again", "Άφησε μια ομάδα σε αναμονή να συνδεθεί ξανά", (*cli).reopen},
	{"backup", "[--out <path>]", "Write a backup without private keys", "Γράψε αντίγραφο χωρίς ιδιωτικά κλειδιά", (*cli).backup},
	{"restore", "<file>", "Put a backup back", "Επανάφερε ένα αντίγραφο", (*cli).restore},
	{"exits", "list | prepare | import | remove", "Exits this gateway can use", "Έξοδοι που μπορεί να χρησιμοποιεί η πύλη", (*cli).exits},
	{"filters", "list | import", "Filter lists of this gateway", "Λίστες φίλτρων αυτής της πύλης", (*cli).filters},
}

var exitCommands = []command{
	{"init", "--device-key <key>", "Make this server your exit and add the first computer", "Κάνε αυτόν τον server έξοδό σου και πρόσθεσε τον πρώτο υπολογιστή", (*cli).exitInit},
	{"confirm", "", "Keep the setup. Run it from a new SSH connection", "Κράτησε τη ρύθμιση. Εκτέλεσέ το από νέα σύνδεση SSH", (*cli).confirmSetup},
	{"add", "--device-key <key> [--label <name>]", "Add another computer", "Πρόσθεσε άλλον υπολογιστή", (*cli).exitAdd},
	{"list", "", "List the computers", "Δείξε τους υπολογιστές", (*cli).exitList},
	{"remove", "--device <fingerprint>", "Remove a computer for good", "Αφαίρεσε οριστικά έναν υπολογιστή", (*cli).exitRemove},
}

var commonCommands = []command{
	{"doctor", "[--json]", "Check everything and say what to do", "Έλεγξε τα πάντα και πες τι χρειάζεται", (*cli).doctor},
	{"preview", "", "Show what a setup would change here", "Δείξε τι θα άλλαζε εδώ μια ρύθμιση", (*cli).previewSetup},
	{"rules", "", "Print the firewall rules in force", "Τύπωσε τους κανόνες firewall που ισχύουν", (*cli).rules},
	{"repair", "", "Build the network of this project again", "Ξαναφτιάξε το δίκτυο αυτού του έργου", (*cli).repair},
	{"undo", "", "Go back to the setup before an unconfirmed one", "Γύρισε στη ρύθμιση πριν από μια ανεπιβεβαίωτη", (*cli).undoSetup},
	{"uninstall", "[--keep-data]", "Remove everything of this project", "Αφαίρεσε ό,τι ανήκει σε αυτό το έργο", (*cli).uninstall},
	{"version", "", "Print the version", "Τύπωσε την έκδοση", (*cli).version},
}

func main() {
	// An import reads a private key, and what a terminal shows is copied into questions.
	defer crash.Report()
	crash.Signals()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	code := newCLI().main(ctx, os.Args[1:])
	stop()
	os.Exit(code)
}

func (c *cli) main(ctx context.Context, args []string) int {
	err := c.dispatch(ctx, args)
	var usage usageError
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return 0
	case errors.As(err, &usage):
		fmt.Fprintln(c.err, usage.text)
		return 2
	case errors.Is(err, errDeclined):
		c.say("Nothing was changed.", "Δεν άλλαξε τίποτα.")
		return 3
	case errors.Is(err, errFound):
		return 1 // the report is on the screen already
	}
	fmt.Fprintln(c.err, c.explain(err))
	return 1
}

func (c *cli) dispatch(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		c.help()
		return nil
	}
	list, name, rest := append(append([]command{}, gatewayCommands...), commonCommands...), args[0], args[1:]
	switch name {
	case "exit":
		if len(rest) == 0 || strings.HasPrefix(rest[0], "-") {
			c.help()
			return nil
		}
		list, name, rest = exitCommands, rest[0], rest[1:]
	case "setup-undo": // started by a timer and at boot, not by people
		return c.automaticUndo(ctx, rest)
	}
	for _, x := range list {
		if x.name == name {
			if c.uid != 0 && name != "version" {
				return usageError{c.tr("This needs root. Run it again with sudo.", "Χρειάζεται δικαιώματα root. Εκτέλεσέ το ξανά με sudo.")}
			}
			return x.run(c, ctx, rest)
		}
	}
	return usageError{c.tr("There is no such command. Run cavectl help to see the list.", "Δεν υπάρχει τέτοια εντολή. Η cavectl help δείχνει τη λίστα.")}
}

func (c *cli) help() {
	show := func(title, before string, list []command) {
		fmt.Fprintf(c.out, "\n%s\n", title)
		for _, x := range list {
			fmt.Fprintf(c.out, "  %-46s %s\n", strings.TrimSpace("cavectl "+before+x.name+" "+x.args), c.tr(x.en, x.el))
		}
	}
	c.say("cavectl manages this gateway or exit server, also without a network.", "Το cavectl διαχειρίζεται αυτή την πύλη ή τον server εξόδου, και χωρίς δίκτυο.")
	show(c.tr("Home gateway", "Πύλη σπιτιού"), "", gatewayCommands)
	show(c.tr("Exit server", "Server εξόδου"), "exit ", exitCommands)
	show(c.tr("Both", "Και τα δύο"), "", commonCommands)
	fmt.Fprintf(c.out, "\n%s\n", c.tr("Add --help to a command to see its options. Set LANG=el_GR.UTF-8 for Greek.", "Με --help σε μια εντολή βλέπεις τις επιλογές της. Με LANG=en_US.UTF-8 η γλώσσα γίνεται αγγλική."))
}

func (c *cli) version(context.Context, []string) error {
	fmt.Fprintln(c.out, "cavectl", gatewayhost.Version)
	return nil
}
