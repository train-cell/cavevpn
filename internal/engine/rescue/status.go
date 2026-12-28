package rescue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/ipc"
)

// labels are the words of the window and the tray, so that all three say the
// same about the same moment. Greek first, English second.
var labels = map[string][2]string{
	"OFF":           {"VPN κλειστό", "VPN is off"},
	"LOCAL_FILTERS": {"Φίλτρα ενεργά · VPN κλειστό", "Filters on · VPN off"},
	"PAUSED":        {"Παύση μέχρι τις {time}", "Paused until {time}"},
	"RECOVERING":    {"Επαναφορά δικτύου σε εξέλιξη", "Restoring the network"},
	"DISCONNECTING": {"Αποσύνδεση και έλεγχος ρυθμίσεων", "Disconnecting and checking settings"},
	"CONNECTING":    {"Δημιουργία ασφαλούς σύνδεσης", "Creating a secure connection"},
	"CHECKING":      {"Έλεγχος εξόδου και DNS", "Checking the exit and DNS"},
	"HOME_ACTIVE":   {"Φίλτρα ενεργά · Οικιακή IP ορατή", "Filters on · Home IP visible"},
	"EXIT_ACTIVE":   {"Εξωτερική έξοδος ενεργή", "External exit active"},
	"DEGRADED":      {"Περιορισμένη προστασία", "Limited protection"},
	"BLOCKED":       {"Το Internet έχει διακοπεί για προστασία", "Internet is cut for protection"},
	"ERROR":         {"Δεν επιβεβαιώθηκε προστασία", "Protection not confirmed"},
}

// Status prints what the service says right now. Unlike Doctor it asks nobody
// else: without an answer nothing about the protection is claimed.
func (c *Console) Status(ctx context.Context) int {
	nc, err := c.Dial()
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return c.unanswered("PERMISSION_DENIED")
		}
		return c.unanswered("")
	}
	s := &scene{client: ipc.NewClient(nc)}
	defer s.close()
	var raw json.RawMessage
	if err := c.ask(ctx, s, "core.snapshot", struct{}{}, &raw); err != nil {
		if err.Error() == "PERMISSION_DENIED" {
			return c.unanswered("PERMISSION_DENIED")
		}
		return c.unanswered("silent")
	}
	var now contracts.Snapshot
	if err := json.Unmarshal(raw, &now); err != nil {
		return c.unanswered("silent")
	}
	if c.JSON {
		b, _ := json.MarshalIndent(raw, "", "  ")
		fmt.Fprintln(c.Out, string(b))
		return Fine
	}
	fmt.Fprintln(c.Out, c.label(now))
	wanted, line := now.ActiveExitID, "exit active"
	if wanted == nil {
		wanted, line = now.RequestedExitID, "exit wanted"
	}
	var exits contracts.ExitsListResponse
	if wanted != nil && c.ask(ctx, s, "exits.list", struct{}{}, &exits) == nil {
		for _, x := range exits.Items {
			if x.ExitID == *wanted {
				c.say(line, x.Label)
			}
		}
	}
	if o := now.Operation; o != nil {
		c.say("operation", o.Type, o.Stage, o.Result, o.OperationID)
	}
	if now.ReasonCode != nil {
		c.why(*now.ReasonCode)
	}
	return Fine
}

func (c *Console) label(s contracts.Snapshot) string {
	l, ok := labels[s.State]
	if !ok {
		return s.State // of a newer service
	}
	text := l[1]
	if c.Lang == "el" {
		text = l[0]
	}
	until := "?"
	if s.PausedUntil != nil {
		if t, err := time.Parse(time.RFC3339, *s.PausedUntil); err == nil {
			until = t.Local().Format("15:04")
		}
	}
	return strings.ReplaceAll(text, "{time}", until)
}

// unanswered never repeats an older state. With --json nothing is printed,
// because a program must not take an explanation for a state.
func (c *Console) unanswered(why string) int {
	code := Attention
	if why == "PERMISSION_DENIED" {
		code = Cannot
	}
	if c.JSON {
		return code
	}
	c.say("not confirmed")
	switch why {
	case "PERMISSION_DENIED":
		c.why(why)
	case "silent":
		c.say("agent silent")
		c.say("next stop", c.Stop, c.Start)
	default:
		c.say("agent absent")
		c.say("next start", c.Start)
	}
	return code
}
