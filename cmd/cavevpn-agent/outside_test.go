package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// here marks a file that opens connections or starts programs, but only on this
// computer.
const here = ""

// outside says which rows of the table in docs/telemetry.md the code of a file
// is behind. A new file that can reach somebody has to be added here, and what
// it does to the table.
var outside = map[string][]string{
	"internal/advice/model.go":                  {"A language model on this computer"},
	"internal/dns/client.go":                    {"The DNS of the exit or home gateway"},
	"internal/dns/relay/look.go":                {"The DNS provider you chose"},
	"internal/dns/relay/server.go":              {here}, // to Unbound
	"internal/dns/relay/control.go":             {here},
	"internal/dns/relay/sockets.go":             {here},
	"internal/dns/relay/process.go":             {here},
	"internal/engine/daemon/network.go":         {"The DNS of the network you are on", "The DNS of the exit or home gateway", "Your other exits"},
	"internal/filters/download.go":              {"The sources of the filter lists"},
	"internal/gatewayclient/admin.go":           {"A gateway you manage"},
	"internal/gatewayclient/dial.go":            {"A gateway you manage"},
	"internal/gatewayclient/ssh_unix.go":        {"A gateway you manage"},
	"internal/gatewayclient/knock.go":           {"A home gateway you join"},
	"internal/ipc/unix.go":                      {here},
	"internal/platform/darwin/host_darwin.go":   {"`192.0.2.1` and `2001:db8::1`", "The DNS of the exit or home gateway"},
	"internal/platform/darwin/tunnel_darwin.go": {"The server of the exit or home gateway in use"},
	"internal/platform/linux/verify_linux.go":   {"`192.0.2.1` and `2001:db8::1`", "The DNS of the exit or home gateway"},
	"internal/platform/windows/host_windows.go": {"`192.0.2.1` and `2001:db8::1`", "The DNS of the exit or home gateway"},
	"internal/pathsize/pathsize.go":             {"The exit itself, inside the tunnel"},
	"internal/resolver/program.go":              {here},
	"internal/resolver/service.go":              {"The DNS provider you chose"}, // Unbound is the program that asks
	"internal/secrets/keychain.go":              {here},
	"internal/secrets/keeper_linux.go":          {here},
	"internal/speed/test.go":                    {"The server that measures your line"},
	"internal/updates/fetch.go":                 {"The source of updates"},
	"internal/updates/module.go":                {"The source of updates"},
	"internal/verify/verify.go":                 {"The service that checks the exit's address", "The DNS of the exit or home gateway"},
	"cmd/cavevpn-agent/platform_darwin.go":      {here},
	"cmd/cavevpn-agent/platform_linux.go":       {here},
}

// The window itself reaches nobody. It asks the system to open a page.
const fromTheWindow = "Help pages"

// reaching are the names that open a connection or start another program.
var reaching = map[string]*regexp.Regexp{
	"net":                             regexp.MustCompile(`^(Dial.*|Listen(Packet|UDP|IP|MulticastUDP|Config)|Resolver|DefaultResolver|Lookup.*|Resolve.*Addr)$`),
	"net/http":                        regexp.MustCompile(`^(Client|DefaultClient|Transport|DefaultTransport|Get|Head|Post.*)$`),
	"net/smtp":                        regexp.MustCompile(`.`),
	"net/rpc":                         regexp.MustCompile(`.`),
	"crypto/tls":                      regexp.MustCompile(`^(Dial.*|Client)$`),
	"os/exec":                         regexp.MustCompile(`^Command.*$`),
	"os":                              regexp.MustCompile(`^StartProcess$`),
	"golang.zx2c4.com/wireguard/conn": regexp.MustCompile(`^New.*Bind$`),
	"github.com/train-cell/cavevpn/internal/dns": regexp.MustCompile(`^(Exchange|Addresses)$`),
	"golang.org/x/sys/unix":                      regexp.MustCompile(`^(Connect|Sendto|Sendmsg.*)$`),
	"golang.org/x/sys/windows":                   regexp.MustCompile(`^(Connect.*|WSASend.*|CreateProcess.*)$`),
	"golang.org/x/net/icmp":                      regexp.MustCompile(`^ListenPacket$`),
	"golang.org/x/crypto/ssh":                    regexp.MustCompile(`^(Dial|NewClient.*)$`),
}

// TestEveryCallToTheOutsideIsDocumented compares the code of the service, for
// all systems, with the table that people read. It finds places that could call
// somebody. What they really send is shown by the captures in the lab.
func TestEveryCallToTheOutsideIsDocumented(t *testing.T) {
	const module = "github.com/train-cell/cavevpn/"
	root := filepath.Join("..", "..")
	found, seen, todo := map[string][]string{}, map[string]bool{}, []string{"cmd/cavevpn-agent"}
	for len(todo) > 0 {
		dir := todo[0]
		if todo = todo[1:]; seen[dir] {
			continue
		}
		seen[dir] = true
		files, _ := filepath.Glob(filepath.Join(root, dir, "*.go"))
		if len(files) == 0 {
			t.Errorf("no code in %s", dir)
		}
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			names := map[string]string{} // as the file calls a package
			for _, i := range f.Imports {
				path := strings.Trim(i.Path.Value, `"`)
				if p, ok := strings.CutPrefix(path, module); ok {
					todo = append(todo, p)
				}
				name := path[strings.LastIndex(path, "/")+1:]
				if i.Name != nil {
					name = i.Name.Name
				}
				names[name] = path
			}
			ast.Inspect(f, func(n ast.Node) bool {
				if s, ok := n.(*ast.SelectorExpr); ok {
					if x, ok := s.X.(*ast.Ident); ok && reaching[names[x.Name]] != nil && reaching[names[x.Name]].MatchString(s.Sel.Name) {
						name := filepath.ToSlash(filepath.Join(dir, filepath.Base(file)))
						found[name] = append(found[name], x.Name+"."+s.Sel.Name)
					}
				}
				return true
			})
		}
	}
	rows := map[string]bool{fromTheWindow: true}
	for file, calls := range found {
		if outside[file] == nil {
			t.Errorf("%s uses %s. Say in the table of docs/telemetry.md whom it reaches.", file, strings.Join(slices.Compact(calls), ", "))
		}
	}
	for file, to := range outside {
		if found[file] == nil {
			t.Errorf("%s reaches nobody any more", file)
		}
		for _, r := range to {
			if r != here {
				rows[r] = true
			}
		}
	}

	en, el := calls(t, filepath.Join(root, "docs/telemetry.md"), "## Calls to the outside"), calls(t, filepath.Join(root, "docs/el/telemetry.md"), "## Κλήσεις προς τα έξω")
	var names []string
	for _, r := range en {
		names = append(names, r[0])
	}
	slices.Sort(names)
	if want := slices.Sorted(maps.Keys(rows)); !slices.Equal(names, want) {
		t.Errorf("the table names\n%s\nand the code reaches\n%s", strings.Join(names, "\n"), strings.Join(want, "\n"))
	}
	if len(en) != len(el) {
		t.Errorf("%d rows in English and %d in Greek", len(en), len(el))
	}
	for _, r := range slices.Concat(en, el) {
		if len(r) != 5 || slices.Contains(r, "") {
			t.Errorf("a row without all answers: %q", r)
		}
	}

	// The window cannot reach anybody by itself.
	b, err := os.ReadFile(filepath.Join(root, "apps/desktop/src-tauri/tauri.conf.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"connect-src": "'self' ipc: http://ipc.localhost"`) {
		t.Error("the window may connect to something new")
	}
}

// calls reads the rows of the table below a heading.
func calls(t *testing.T, file, heading string) (rows [][]string) {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	_, text, ok := strings.Cut(string(b), heading+"\n")
	if !ok {
		t.Fatalf("%s has no %q", file, heading)
	}
	text, _, _ = strings.Cut(text, "\n## ")
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "| ") {
			cells := strings.Split(strings.Trim(line, "| "), " | ")
			for i := range cells {
				cells[i] = strings.TrimSpace(cells[i])
			}
			rows = append(rows, cells)
		}
	}
	if len(rows) < 2 {
		t.Fatalf("%s has no table", file)
	}
	return rows[1:] // without the names of the columns
}
