package darwin

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// box is a folder that stands for a whole Mac. Commands that would change the
// system only write down that they were called.
type box struct {
	t    *testing.T
	root string
}

func newBox(t *testing.T) box {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs a shell")
	}
	b := box{t, t.TempDir()}
	for _, d := range []string{"path", "daemons", "links", "Cave VPN/bin"} {
		if err := os.MkdirAll(filepath.Join(b.root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []string{"awk", "grep", "seq", "cat", "rm", "ln", "mkdir", "dirname"} {
		p, err := exec.LookPath(c)
		if err != nil {
			t.Skip("needs " + c)
		}
		if err := os.Symlink(p, filepath.Join(b.root, "path", c)); err != nil {
			t.Fatal(err)
		}
	}
	b.program("path/id", "echo 0")
	for _, c := range []string{"dscl", "chown", "chmod", "launchctl", "security"} {
		b.program("path/"+c, "")
	}
	b.program("Cave VPN/bin/cavevpn-agent", "")
	b.file("daemons/io.github.train-cell.cavevpn.agent.plist", "")
	return b
}

func (b box) file(name, text string) {
	b.t.Helper()
	if err := os.WriteFile(filepath.Join(b.root, name), []byte(text), 0o755); err != nil {
		b.t.Fatal(err)
	}
}

// program notes its call and then does what then says. All of them are links to
// one file: macOS examines every new program before its first start, which takes
// seconds on a busy computer.
func (b box) program(name, then string) {
	b.t.Helper()
	one, err := filepath.Abs("testdata/program")
	if err != nil {
		b.t.Fatal(err)
	}
	at := filepath.Join(b.root, name)
	if err := os.Remove(at); err != nil && !os.IsNotExist(err) {
		b.t.Fatal(err)
	}
	if err := os.Symlink(one, at); err != nil {
		b.t.Fatal(err)
	}
	b.file(name+".then", then+"\n")
}

func (b box) exists(name string) bool {
	_, err := os.Lstat(filepath.Join(b.root, name))
	return err == nil
}

// run runs one of the scripts inside the box.
func (b box) run(script string, args ...string) (out string, calls []string, err error) {
	b.t.Helper()
	raw, err := os.ReadFile("../../../native/macos/" + script)
	if err != nil {
		b.t.Fatal(err)
	}
	s := strings.NewReplacer(
		"/usr/bin:/bin:/usr/sbin:/sbin", filepath.Join(b.root, "path"),
		"/Library/Application Support/Cave VPN", filepath.Join(b.root, "Cave VPN"),
		"/Library/LaunchDaemons", filepath.Join(b.root, "daemons"),
		"/usr/local/bin", filepath.Join(b.root, "links"),
		"/Library/Keychains/System.keychain", "KEYCHAIN",
	).Replace(string(raw))
	for _, real := range []string{"/Library/", "/usr/local", "/usr/sbin", "/System", "/etc"} {
		if strings.Contains(strings.ReplaceAll(s, b.root, ""), real) {
			b.t.Fatalf("the script would leave the box: it still names %s", real)
		}
	}
	c := exec.Command("/bin/sh", append([]string{"-s", "--"}, args...)...)
	c.Stdin, c.Env = strings.NewReader(s), []string{"PATH=" + filepath.Join(b.root, "path"), "CALLS=" + filepath.Join(b.root, "calls")}
	o, err := c.CombinedOutput()
	log, _ := os.ReadFile(filepath.Join(b.root, "calls"))
	return string(o), strings.Split(strings.TrimSpace(string(log)), "\n"), err
}

func at(calls []string, start string) int {
	for i, c := range calls {
		if strings.HasPrefix(c, start) {
			return i
		}
	}
	return -1
}

func TestInstallAllowsThePersonAtTheScreen(t *testing.T) {
	for name, c := range map[string]struct {
		screen, agent string // what stat and the agent do
		allowed       string
		told          bool // the command is printed
	}{
		"somebody is signed in":    {"echo 501", "", "501", false},
		"an account of a company":  {"echo 1866374211", "", "1866374211", false},
		"nobody is signed in":      {"echo 0", "", "", true},
		"the setup of a new Mac":   {"echo 248", "", "", true},
		"no answer":                {"exit 1", "", "", true},
		"an answer without sense":  {"echo what", "", "", true},
		"the agent cannot save it": {"echo 501", "exit 1", "501", true},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBox(t)
			b.program("path/stat", c.screen)
			b.program("Cave VPN/bin/cavevpn-agent", c.agent)
			out, calls, err := b.run("postinstall")
			if err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			var allowed []string
			for _, l := range calls {
				if id, ok := strings.CutPrefix(l, "cavevpn-agent allow "); ok {
					allowed = append(allowed, id)
				}
			}
			if strings.Join(allowed, " ") != c.allowed {
				t.Errorf("allowed %q, want %q", allowed, c.allowed)
			}
			if got := strings.Contains(out, "cavevpn-agent\" allow ID"); got != c.told {
				t.Errorf("told how to do it: %v, want %v\n%s", got, c.told, out)
			}
			// The program must be out of everybody's reach before the
			// administrator runs it, and the agent reads the list at its start.
			own, allow, start := at(calls, "chown -R root:wheel"), at(calls, "cavevpn-agent allow"), at(calls, "launchctl bootstrap")
			if start < 0 || own < 0 || allow >= 0 && (allow < own || allow > start) {
				t.Errorf("wrong order: %q", calls)
			}
			if !b.exists("links/cavevpn") || !b.exists("Cave VPN/bin/cavevpn") {
				t.Error("the console tool has no name to call it by")
			}
		})
	}
}

func TestUninstall(t *testing.T) {
	b := newBox(t)
	b.program("Cave VPN/bin/cavevpn", "exit 1")
	b.file("links/cavevpn", "")
	out, calls, err := b.run("uninstall")
	if err == nil || !b.exists("Cave VPN/bin") || !b.exists("links/cavevpn") {
		t.Errorf("files are gone although something of ours is still active: %s", out)
	}
	if stop, undo := at(calls, "launchctl bootout"), at(calls, "cavevpn recover --yes"); stop < 0 || undo < stop {
		t.Errorf("wrong order, or it would wait for an answer: %q", calls)
	}

	b.program("Cave VPN/bin/cavevpn", "")
	b.file("Cave VPN/profile", "")
	if out, _, err := b.run("uninstall"); err != nil || b.exists("Cave VPN/bin") || b.exists("links/cavevpn") ||
		b.exists("daemons/io.github.train-cell.cavevpn.agent.plist") {
		t.Errorf("%v: %s", err, out)
	}
	if !b.exists("Cave VPN/profile") {
		t.Error("the person's data is gone without being asked for")
	}
	if out, _, err := b.run("uninstall", "--with-data"); err != nil || b.exists("Cave VPN") {
		t.Errorf("%v: %s", err, out)
	}
}
