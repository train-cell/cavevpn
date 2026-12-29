package explain

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode"

	"github.com/train-cell/cavevpn/internal/platform/darwin"
	"github.com/train-cell/cavevpn/internal/platform/linux"
)

func TestTexts(t *testing.T) {
	seen := map[string]bool{}
	for _, e := range All() {
		if seen[e.Code] {
			t.Errorf("%s is there twice", e.Code)
		}
		seen[e.Code] = true
		if (e.El.Do == "") != (e.En.Do == "") {
			t.Errorf("%s: only one language says what to do", e.Code)
		}
		for lang, s := range map[string]string{"el": e.El.What, "en": e.En.What, "el do": e.El.Do, "en do": e.En.Do} {
			if s == "" && strings.HasSuffix(lang, "do") {
				continue
			}
			if !strings.HasSuffix(s, ".") || strings.ContainsAny(s, "—–!|") || strings.TrimSpace(s) != s {
				t.Errorf("%s %s: %q", e.Code, lang, s)
			}
			if greek := strings.ContainsFunc(s, func(r rune) bool { return unicode.Is(unicode.Greek, r) }); greek != strings.HasPrefix(lang, "el") {
				t.Errorf("%s %s is in the wrong language: %q", e.Code, lang, s)
			}
		}
	}
	if x := For("SOMETHING_NEW", "en"); !strings.Contains(x.What, "SOMETHING_NEW") {
		t.Errorf("%+v", x)
	}
}

func TestLang(t *testing.T) {
	for locale, want := range map[string]string{"el_GR.UTF-8": "el", "el": "el", "EL-gr": "el", "en_US": "en", "": "en", "C": "en", "elx": "en"} {
		if got := Lang(locale); got != want {
			t.Errorf("%q reads %s", locale, got)
		}
	}
}

// Codes that are not reasons: states, stages, modes, lines of the history that
// the app words itself, and names from file formats and other programs.
var other = regexp.MustCompile(`^(OFF|LOCAL_FILTERS?|PAUSED|RECOVERING|DISCONNECTING|CONNECTING|CHECKING|HOME_ACTIVE|EXIT_ACTIVE|DEGRADED|BLOCKED|ERROR|` +
	`DIRECT|HOME_GATEWAY|GATEWAY_EXIT|EXIT_SERVER|DNS_ONLY|PREFLIGHT|PREPARING|GUARDED|TUNNELING|VERIFYING|MONITORING|COMMITTING|` +
	`CONNECTED|RECONNECTED|CONNECT_FAILED|PROTECTION_LIMITED|PROTECTION_RESTORED|PROTECTION_UNCONFIRMED|TRAFFIC_BLOCKED|SETTINGS_ROLLED_BACK|` +
	`CVE1|CVS1|MIT|DNS|GET|ID|USB|VACUUM|BFE|SY|LS|NONE|OPEN|CREDENTIALS_DIRECTORY|NOTIFY_SOCKET|LANG|LC_ALL|LC_MESSAGES)$`)

// Every code that a part of the agent can send has a text.
func TestNoCodeWithoutText(t *testing.T) {
	code, n := regexp.MustCompile(`"([A-Z][A-Z0-9]*(?:_[A-Z0-9]+)*)"`), 0
	for _, dir := range []string{"advice", "engine", "engine/rescue", "engine/daemon", "filters", "exits", "speed", "wgconf", "resolver", "verify", "secrets", "invite", "netstate",
		"gatewayclient", "telemetry", "updates", "platform", "platform/linux", "platform/darwin", "platform/windows", "../cmd/cavevpn-agent"} {
		files, _ := filepath.Glob("../" + dir + "/*.go")
		if len(files) == 0 {
			t.Errorf("no program text in %s", dir)
		}
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range code.FindAllStringSubmatch(string(b), -1) {
				if len(m[1]) > 1 && !other.MatchString(m[1]) {
					n++
					if !Has(m[1]) {
						t.Errorf("%s in %s has no text", m[1], f)
					}
				}
			}
		}
	}
	// The app adds reasons of its own.
	reason, inApp := regexp.MustCompile(`(?:refuse\(|"reason", )"([A-Z][A-Z0-9_]*)"`), 0
	for _, dir := range []string{"../../crates/core/src", "../../apps/desktop/src-tauri/src"} {
		files, _ := filepath.Glob(dir + "/*.rs")
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range reason.FindAllStringSubmatch(string(b), -1) {
				if inApp++; !Has(m[1]) {
					t.Errorf("%s in %s has no text", m[1], f)
				}
			}
		}
	}
	if n < 250 || inApp < 5 {
		t.Errorf("only %d codes found, %d in the app", n, inApp)
	}
}

// Everything that can be missing has a text too, or a person reads the name of a
// thing and nothing else.
func TestNothingMissingWithoutText(t *testing.T) {
	line := regexp.MustCompile(`\bmissing\(|"missing":|[mM]issing\w* += |\b(?:miss|noV6|noDNS|tunnel) = |need (?::= \[\]string|= append)|return \[\]string\{"pf-|^\s+(?:NoExit|NotAllowed|Disabled|Expired|NoDNS|NoExpectedIP) += `)
	name := regexp.MustCompile(`"([a-z_][a-z0-9_.-]*[a-z0-9])"`)
	// Words from the same lines that name something else.
	skip := regexp.MustCompile(`^(missing|field|rule|rule\.source|rule\.action)$`)
	found := map[string]bool{}
	for _, pattern := range []string{"../engine/*.go", "../exits/*.go", "../secrets/*.go", "../platform/linux/*.go", "../platform/darwin/*.go", "../platform/windows/*.go"} {
		files, _ := filepath.Glob(pattern)
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for _, l := range strings.Split(string(b), "\n") {
				if !line.MatchString(l) {
					continue
				}
				for _, m := range name.FindAllStringSubmatch(l, -1) {
					if !skip.MatchString(m[1]) {
						found[m[1]] = true
						if !Has(m[1]) {
							t.Errorf("%s in %s has no text", m[1], f)
						}
					}
				}
			}
		}
	}
	for _, a := range []string{linux.DNSAccount, darwin.DNSAccount} {
		found[a+"-account"] = true
	}
	found[linux.GuardUnit] = true
	for _, e := range lacking {
		if !found[e.Code] {
			t.Errorf("nothing sends %s", e.Code)
		}
	}
}

const begin, end = "<!-- reason codes: begin -->\n", "<!-- reason codes: end -->"

func documented() string {
	var b strings.Builder
	group := ""
	for _, e := range All() {
		if e.Group != group {
			group = e.Group
			b.WriteString("\n### " + group + "\n\n| Code | Ελληνικά | English |\n|---|---|---|\n")
		}
		b.WriteString("| `" + e.Code + "` | " + strings.TrimSpace(e.El.What+" "+e.El.Do) + " | " + strings.TrimSpace(e.En.What+" "+e.En.Do) + " |\n")
	}
	return b.String() + "\n"
}

// The table in the documentation is this table. To write it again:
// CAVEVPN_WRITE_DOCS=1 go test ./internal/explain
func TestDocumentation(t *testing.T) {
	const path = "../../docs/ipc.md"
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	head, rest, ok := strings.Cut(string(b), begin)
	_, foot, ok2 := strings.Cut(rest, end)
	if !ok || !ok2 {
		t.Fatal("docs/ipc.md has no place for the reason codes")
	}
	want := head + begin + documented() + end + foot
	if string(b) == want {
		return
	}
	if os.Getenv("CAVEVPN_WRITE_DOCS") == "" {
		t.Fatal("docs/ipc.md has other reason codes than the program")
	}
	if err := os.WriteFile(path, []byte(want), 0o644); err != nil {
		t.Fatal(err)
	}
}
