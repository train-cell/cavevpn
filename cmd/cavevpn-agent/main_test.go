package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	lists "github.com/train-cell/cavevpn/data/filters"
	"github.com/train-cell/cavevpn/internal/engine/rescue"
	"github.com/train-cell/cavevpn/internal/filters"
)

func TestTheNameDecides(t *testing.T) {
	for arg0, want := range map[string]string{
		"cavevpn": "cavevpn", "/usr/bin/cavevpn": "cavevpn", `C:\Program Files\Cave VPN\cavevpn.exe`: "cavevpn", `C:\X\CaveVPN.EXE`: "cavevpn",
		"/usr/libexec/cavevpn/cavevpn-agent": "cavevpn-agent", `C:\Program Files\Cave VPN\cavevpn-agent.exe`: "cavevpn-agent", "": "",
	} {
		if got := called(arg0); got != want {
			t.Errorf("%q is %q", arg0, got)
		}
	}
}

// What this program knows is said. It does not guess at the app and its map.
func TestVersionsAreToldApart(t *testing.T) {
	p := parts()
	if p["service"].Version != version {
		t.Errorf("service: %q", p["service"].Version)
	}
	l, err := filters.Open(t.TempDir(), lists.Files, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ads := l.Category("ads", 0, time.Now()).Version; ads == nil || p["filters"].Version != *ads {
		t.Errorf("filters: %q", p["filters"].Version)
	}
	for _, c := range []string{"app", "atlas"} {
		if v := p[c].Version; v != "" {
			t.Errorf("%s: %q", c, v)
		}
	}
	for c, x := range p {
		if x.Root != "" {
			t.Errorf("an update may replace the files of %s, which belong to the system", c)
		}
	}
}

func TestConsoleArguments(t *testing.T) {
	for _, args := range [][]string{{}, {"run"}, {"dns-relay"}, {"allow", "1000"}, {"manage", "office.json"}, {"unmanage"}, {"doctor", "recover"}, {"doctor", "--yes"}, {"status", "--yes"}, {"status", "doctor"}, {"recover", "--json"},
		{"doctor", "--lang", "fr"}, {"doctor", "--lang"}, {"--yes"}, {"speed", "--yes"}, {"speed", "--server"}, {"speed", "--server", "http://speed.example.net"}, {"speed", "--server", "somebody"}, {"speed", "--json", "--server", "cloudflare"},
		{"status", "--server", "cloudflare"}, {"recover", "--yes", "--server", "cloudflare"}, {"recover", "--force"}, {"--help"}, {"restore-settings", "--json"}, {"restore-settings", "agent.db"}} {
		var out bytes.Buffer
		if code := console(args, strings.NewReader("y\n"), &out); code != rescue.Usage || !strings.Contains(out.String(), "cavevpn doctor") {
			t.Errorf("%v ends with %d\n%s", args, code, &out)
		}
	}
	var out bytes.Buffer
	if code := console([]string{"version"}, nil, &out); code != 0 || out.String() != version+"\n" {
		t.Errorf("%d %s", code, &out)
	}
}

// The built program under both names: cavevpn never becomes the service, and
// the service never undoes anything.
func TestBothNames(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the program")
	}
	dir, program := t.TempDir(), ""
	if runtime.GOOS == "windows" {
		program = ".exe"
	}
	agent := filepath.Join(dir, "cavevpn-agent"+program)
	if b, err := exec.Command("go", "build", "-o", agent, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	short := filepath.Join(dir, "cavevpn"+program)
	if err := os.Symlink(agent, short); err != nil {
		t.Skip("no links here")
	}
	for _, c := range []struct {
		program string
		args    []string
		code    int
		says    string
	}{
		{short, []string{"run"}, 2, "cavevpn doctor"},
		{short, nil, 2, "cavevpn doctor"},
		{short, []string{"dns-relay", "listen=127.0.0.1:1"}, 2, "cavevpn doctor"},
		{agent, []string{"recover"}, 2, "use cavevpn instead"},
		{agent, []string{"doctor"}, 2, "use cavevpn instead"},
		{agent, []string{"recover", "--yes"}, 2, "use cavevpn instead"},
		{agent, []string{"version"}, 0, version},
	} {
		b, _ := exec.Command(c.program, c.args...).CombinedOutput()
		cmd := exec.Command(c.program, c.args...)
		_ = cmd.Run()
		if code := cmd.ProcessState.ExitCode(); code != c.code || !strings.Contains(string(b), c.says) {
			t.Errorf("%s %v ends with %d\n%s", filepath.Base(c.program), c.args, code, b)
		}
	}
	if !admin() { // with these rights it would really start
		b, _ := exec.Command(agent).CombinedOutput()
		if !strings.Contains(string(b), "PERMISSION_DENIED") {
			t.Errorf("the service without rights says %s", b)
		}
	}
}
