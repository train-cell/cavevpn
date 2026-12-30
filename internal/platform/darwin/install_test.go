package darwin

import (
	"fmt"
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
	for _, d := range []string{"path", "daemons", "links", "run/cavevpn", "Applications/Cave VPN.app/Contents", "Cave VPN/bin", "Cave VPN/doc"} {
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
	for _, c := range []string{"dscl", "chown", "chmod", "security", "pkgutil", "sleep"} {
		b.program("path/"+c, "")
	}
	b.launchctl(0)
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

// program notes its call and then does what then says.
func (b box) program(name, then string) {
	b.t.Helper()
	b.file(name+".does", fmt.Sprintf("echo \"${0##*/} $*\" >> '%s/calls'\n%s\n", b.root, then))
	same, err := filepath.Abs("testdata/program")
	if err != nil {
		b.t.Fatal(err)
	}
	if err := os.Symlink(same, filepath.Join(b.root, name)); err != nil && !os.IsExist(err) {
		b.t.Fatal(err)
	}
}

// launchctl knows no service, or for so many questions still the one that is
// just ending. As long as that is there, no other one can start.
func (b box) launchctl(ending int) {
	b.t.Helper()
	b.file("ending", strings.Repeat("x", ending))
	b.program("path/launchctl", fmt.Sprintf(`left=$(cat '%[1]s/ending')
case "$1" in
print) [ -n "$left" ] || exit 113 ;;
bootstrap) [ -z "$left" ] || { printf %%s "${left#x}" > '%[1]s/ending'; echo "Bootstrap failed: 5: Input/output error" >&2; exit 5; } ;;
esac
printf %%s "${left#x}" > '%[1]s/ending'`, b.root))
}

func (b box) exists(name string) bool {
	_, err := os.Lstat(filepath.Join(b.root, name))
	return err == nil
}

// run runs one of the scripts inside the box.
func (b box) run(script string, args ...string) (out string, calls []string, err error) {
	b.t.Helper()
	return b.runAs("arm64", script, args...)
}

// runAs is run for a package that was built for this processor.
func (b box) runAs(processor, script string, args ...string) (out string, calls []string, err error) {
	b.t.Helper()
	raw, err := os.ReadFile("../../../native/macos/" + script)
	if err != nil {
		b.t.Fatal(err)
	}
	s := strings.NewReplacer(
		"@ARCH@", processor,
		"/usr/bin:/bin:/usr/sbin:/sbin", filepath.Join(b.root, "path"),
		"/Library/Application Support/Cave VPN", filepath.Join(b.root, "Cave VPN"),
		"/Library/LaunchDaemons", filepath.Join(b.root, "daemons"),
		"/usr/local/bin", filepath.Join(b.root, "links"),
		"/Library/Keychains/System.keychain", "KEYCHAIN",
		"/var/run", filepath.Join(b.root, "run"),
		"/Applications", filepath.Join(b.root, "Applications"),
	).Replace(string(raw))
	for _, real := range []string{"/Library/", "/usr/local", "/usr/sbin", "/System", "/etc", "/var/run", "/Applications"} {
		if strings.Contains(strings.ReplaceAll(s, b.root+"/", ""), real) {
			b.t.Fatalf("the script would leave the box: it still names %s", real)
		}
	}
	c := exec.Command("/bin/sh", append([]string{"-s", "--"}, args...)...)
	c.Stdin, c.Env = strings.NewReader(s), []string{"PATH=" + filepath.Join(b.root, "path")}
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

// A Mac with Apple silicon also runs scripts as if it had an Intel processor, so
// the script must not ask what it runs as.
func TestInstallRefusesThePackageForTheOtherProcessor(t *testing.T) {
	for name, c := range map[string]struct {
		wanted, sysctl string
		ok             bool
	}{
		"Apple silicon":                  {"arm64", "echo 1", true},
		"Intel, which has no such value": {"x86_64", "exit 1", true},
		"Intel for Apple silicon":        {"arm64", "exit 1", false},
		"Apple silicon for Intel":        {"x86_64", "echo 1", false},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBox(t)
			b.program("path/sysctl", c.sysctl)
			out, calls, err := b.runAs(c.wanted, "preinstall")
			if (err == nil) != c.ok || c.ok == strings.Contains(out, "PLATFORM_UNSUPPORTED") {
				t.Errorf("%v: %s", err, out)
			}
			if len(calls) != 1 || !strings.HasPrefix(calls[0], "sysctl ") {
				t.Errorf("it did more than ask: %q", calls)
			}
		})
	}
}

// An update finds the old service still ending. launchd refuses the new one for
// so long, and a computer without the service is what an update must not leave.
func TestInstallWaitsForTheOldService(t *testing.T) {
	b := newBox(t)
	b.program("path/stat", "echo 501")
	b.launchctl(5)
	out, calls, err := b.run("postinstall")
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if at(calls, "sleep") < 0 || !strings.HasPrefix(calls[len(calls)-1], "launchctl bootstrap") {
		t.Errorf("it did not try until it worked: %q", calls)
	}
	if strings.Contains(out, "Bootstrap failed") {
		t.Errorf("an error is shown although all is well: %s", out)
	}

	b.launchctl(1000)
	if out, _, err := b.run("postinstall"); err == nil || !strings.Contains(out, "Bootstrap failed") {
		t.Errorf("no service, and it says %v: %s", err, out)
	}
}

// What the service says before it ends must be kept, and kept from others: the
// report of a broken Go program can hold keys.
func TestServiceFile(t *testing.T) {
	raw, err := os.ReadFile("../../../native/macos/io.github.train-cell.cavevpn.agent.plist")
	if err != nil {
		t.Fatal(err)
	}
	flat := strings.Join(strings.Fields(string(raw)), "")
	for _, want := range []string{
		"<key>StandardErrorPath</key><string>/Library/ApplicationSupport/CaveVPN/service.log</string>",
		"<key>GOTRACEBACK</key><string>none</string>",
		"<key>Umask</key><integer>63</integer>", // 077
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("without %s", want)
		}
	}
}

func TestUninstall(t *testing.T) {
	b := newBox(t)
	b.launchctl(4)
	b.file("Cave VPN/service.log", "")
	b.program("Cave VPN/bin/cavevpn", "exit 1")
	b.file("links/cavevpn", "")
	out, calls, err := b.run("uninstall")
	if err == nil || !b.exists("Cave VPN/bin") || !b.exists("links/cavevpn") {
		t.Errorf("files are gone although something of ours is still active: %s", out)
	}
	stop, undo := at(calls, "launchctl bootout"), at(calls, "cavevpn recover --yes")
	if stop < 0 || undo < stop {
		t.Errorf("wrong order, or it would wait for an answer: %q", calls)
	}
	if undo < 1 || !strings.HasPrefix(calls[undo-1], "launchctl print") || at(calls, "sleep") < 0 {
		t.Errorf("it did not wait for the end of the service: %q", calls)
	}

	b.program("Cave VPN/bin/cavevpn", "")
	b.file("Cave VPN/profile", "")
	out, calls, err = b.run("uninstall")
	if err != nil {
		t.Errorf("%v: %s", err, out)
	}
	for _, left := range []string{"Cave VPN/bin", "Cave VPN/doc", "Cave VPN/service.log", "links/cavevpn", "run/cavevpn",
		"daemons/io.github.train-cell.cavevpn.agent.plist", "Applications/Cave VPN.app"} {
		if b.exists(left) {
			t.Errorf("%s is left behind", left)
		}
	}
	if !b.exists("Applications") || !b.exists("run") {
		t.Error("it removed a folder of the system")
	}
	if at(calls, "pkgutil --forget io.github.train-cell.cavevpn") < 0 {
		t.Error("the system still believes that the package is installed")
	}
	if !b.exists("Cave VPN/profile") {
		t.Error("the person's data is gone without being asked for")
	}
	if out, _, err := b.run("uninstall", "--with-data"); err != nil || b.exists("Cave VPN") {
		t.Errorf("%v: %s", err, out)
	}
}
