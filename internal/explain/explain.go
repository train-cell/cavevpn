// Package explain provides deterministic Greek and English explanations of
// real VPN events (P11-04, Section 8, E11-06) plus an optional, disabled-by-
// default local AI provider interface. Missing or failing AI NEVER affects VPN
// operation or deterministic rule explanations, and NEVER sends data to cloud.
package explain

type Event struct {
	Code    string
	Leg     string
	Missing string
}

type Result struct {
	Summary       string
	AllowedAction string
	Source        string // "deterministic-rules" | "local-ai"
}

// LocalAIProvider is an optional local-only enhancer (disabled by default).
type LocalAIProvider interface {
	ExplainLocal(ev Event, lang string) (string, error)
}

var elSummary = map[string][2]string{
	"PERMISSION_DENIED":    {"Δεν δόθηκε άδεια δικτύου από το λειτουργικό.", "Επανέλαβε ρητά αφού εγκρίνεις την άδεια."},
	"POLICY_MANAGED":       {"Αυτή τη ρύθμιση ελέγχει ο διαχειριστής συστήματος.", "Προβολή μόνο για ανάγνωση."},
	"AGENT_UNREACHABLE":    {"Δεν μπορώ να επιβεβαιώσω την τρέχουσα προστασία.", "Επανασύνδεση IPC ή χρήση τοπικής κονσόλας cavectl."},
	"PROFILE_UNSUPPORTED":  {"Το προφίλ ζητά μη διαθέσιμη δυνατότητα.", "Έλεγξε τα ασύμβατα πεδία χωρίς αθόρυβη υποβάθμιση."},
	"STALE_REVISION":       {"Η πολιτική άλλαξε όσο την επεξεργαζόσουν.", "Ανανέωση και νέα προεπισκόπηση."},
	"NO_SAFE_EXIT":         {"Καμία έξοδος δεν καλύπτει το προφίλ.", "Επίλεξε άλλη εξουσιοδοτημένη έξοδο ή άλλαξε ρητά απαιτήσεις."},
	"DNS_UNAVAILABLE":      {"Δεν επιβεβαιώθηκε το προστατευμένο DNS.", "Εκτέλεσε διαγνωστικό έλεγχο στον resolver."},
	"EXIT_MISMATCH":        {"Η έξοδος διαφέρει από την αναμενόμενη.", "Κράτησε τον αποκλεισμό και επανέλεγξε την έξοδο."},
	"VERIFIER_UNREACHABLE": {"Η δημόσια IP δεν επιβεβαιώθηκε πρόσφατα.", "Η σύνδεση μένει ενεργή όσο ισχύουν τα τοπικά τεκμήρια. Δοκίμασε ξανά."},
	"UPDATE_REJECTED":      {"Η ενημέρωση δεν πέρασε τον έλεγχο υπογραφής/έκδοσης.", "Παραμένει η τρέχουσα έκδοση."},
	"RESTORE_CONFLICT":     {"Το δίκτυο άλλαξε από άλλη υπηρεσία.", "Έλεγξε τις επηρεαζόμενες ρυθμίσεις και χρησιμοποίησε ανάκτηση."},
	"STORAGE_FULL":         {"Δεν επαρκεί ο χώρος για ασφαλή εγγραφή journal.", "Διέγραψε προαιρετικό ιστορικό πριν από νέα αλλαγή."},
	"BLOCKED":              {"Το Internet έχει διακοπεί για προστασία.", "Δοκίμασε επανασύνδεση ή άνοιξε τις οδηγίες ανάκτησης."},
}

var enSummary = map[string][2]string{
	"PERMISSION_DENIED":    {"Network permission was denied by the OS.", "Retry explicitly after granting OS permission."},
	"POLICY_MANAGED":       {"This setting is enforced by system policy.", "Read-only view."},
	"AGENT_UNREACHABLE":    {"Cannot confirm current protection state.", "Reconnect IPC or use local cavectl recovery."},
	"PROFILE_UNSUPPORTED":  {"Profile requests an unavailable capability.", "Review incompatible fields without silent downgrade."},
	"STALE_REVISION":       {"Policy changed while editing.", "Refresh state and create a new preview."},
	"NO_SAFE_EXIT":         {"No authorized exit satisfies this profile.", "Pick another exit or explicitly change requirements."},
	"DNS_UNAVAILABLE":      {"Protected DNS could not be confirmed.", "Run resolver diagnostics."},
	"EXIT_MISMATCH":        {"Observed exit differs from expected address.", "Keep strict block active and re-verify exit."},
	"VERIFIER_UNREACHABLE": {"Public IP was not recently confirmed.", "Connection remains active while local proofs hold. Retry probe."},
	"UPDATE_REJECTED":      {"Update failed signature or version verification.", "Current installed version remains active."},
	"RESTORE_CONFLICT":     {"Network settings were changed by another service.", "Inspect affected settings and run recovery."},
	"STORAGE_FULL":         {"Insufficient storage for safe journal persistence.", "Clear optional history before applying changes."},
	"BLOCKED":              {"Internet traffic is blocked for protection.", "Retry connection or open recovery instructions."},
}

// Explain always produces a complete deterministic explanation; optional local
// AI runs ONLY if aiEnabled==true && ai!=nil, and any AI failure falls back
// transparently to deterministic rules (E11-06).
func Explain(e Event, lang string, aiEnabled bool, ai LocalAIProvider) Result {
	table := elSummary
	missingPrefix := " Λείπει: "
	if lang == "en" {
		table = enSummary
		missingPrefix = " Missing: "
	}
	pair, ok := table[e.Code]
	if !ok {
		if lang == "en" {
			pair = [2]string{"Unknown event.", "Inspect diagnostics."}
		} else {
			pair = [2]string{"Άγνωστο συμβάν.", "Έλεγξε τα διαγνωστικά."}
		}
	}
	summary := pair[0]
	if e.Missing != "" {
		summary += missingPrefix + e.Missing + "."
	}
	if aiEnabled && ai != nil {
		if txt, err := ai.ExplainLocal(e, lang); err == nil && txt != "" {
			return Result{Summary: txt, AllowedAction: pair[1], Source: "local-ai"}
		}
	}
	return Result{Summary: summary, AllowedAction: pair[1], Source: "deterministic-rules"}
}
