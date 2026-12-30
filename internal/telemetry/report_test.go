package telemetry

import (
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	contract "github.com/train-cell/cavevpn/internal/ipc/schema"
)

const reportSchema = "../../packages/contracts/files/diagnostics-report.schema.json"

func readSchema(t *testing.T) *contract.Schema {
	t.Helper()
	b, err := os.ReadFile(reportSchema)
	if err != nil {
		t.Fatal(err)
	}
	s, err := contract.Compile(b)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// export saves a report the way the app does.
func export(t *testing.T, m *Module) (content string, fields map[string][]string) {
	t.Helper()
	p := ask[contracts.DiagnosticsPreview](t, m, "diagnostics.preview", map[string]any{"includeRecentCodes": true})
	content = ask[contracts.DiagnosticsSaveResponse](t, m, "diagnostics.save", map[string]any{"previewId": p.PreviewID}).Content
	fields = map[string][]string{}
	for _, f := range p.Fields {
		fields[f.Name] = append(fields[f.Name], f.Value)
	}
	return content, fields
}

func TestSavedReportFitsItsSchema(t *testing.T) {
	s := readSchema(t)
	var names struct {
		Properties struct {
			Fields struct {
				Items struct {
					AnyOf []struct {
						Properties struct{ Name struct{ Const string } }
					}
				}
			}
		}
	}
	raw, _ := os.ReadFile(reportSchema)
	if err := json.Unmarshal(raw, &names); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		l := newLab(t)
		l.set(func() {
			l.answer = func(n int) (agentapi.Counters, error) {
				up, age, count := true, 40*time.Second, uint64(n)*100
				return agentapi.Counters{InterfaceUp: &up, HandshakeAge: &age, RxBytes: &count, TxBytes: &count, DNSQueries: &count, DNSBlocked: ptr(uint64(n)), SessionID: "a"}, nil
			}
		})
		status := contracts.ServiceStatus{AgentVersion: "1.2.3-rc.1", Platform: "macos-arm64", Resolver: "running", SecretStore: "ready", Storage: "ok"}
		m := l.start(t, Options{Status: func() contracts.ServiceStatus { return status }})
		defer m.Stop()
		seen := map[string]bool{}
		check := func(when string) {
			t.Helper()
			content, fields := export(t, m)
			if err := s.ValidateJSON([]byte(content)); err != nil {
				t.Errorf("%s: %v\n%s", when, err, content)
			}
			for name := range fields {
				seen[name] = true
			}
		}
		check("nothing runs")
		l.enter(m, state("EXIT_ACTIVE", "DIRECT"))
		for range 30 {
			m.ObserveProbe(agentapi.Probe{Check: "egressV4", Outcome: "ok", Duration: 41500 * time.Microsecond})
		}
		time.Sleep(3 * time.Minute)
		check("connected")
		bad := state("DEGRADED", "DIRECT")
		bad.ReasonCode, bad.FiltersActive = ptr("DNS_UNAVAILABLE"), []string{"ads", "malware"}
		l.enter(m, bad)
		check("limited")
		status = contracts.ServiceStatus{AgentVersion: "192.0.2.7 " + canary, Platform: canary, Resolver: canary, SecretStore: canary, Storage: canary}
		bad.State, bad.Desired, bad.ReasonCode, bad.FiltersActive, bad.Checks.DNS = canary, canary, ptr(canary), []string{canary}, canary
		l.enter(m, bad)
		check("nonsense")
		for _, x := range names.Properties.Fields.Items.AnyOf {
			if !seen[x.Properties.Name.Const] {
				t.Errorf("no report has a field %q", x.Properties.Name.Const)
			}
		}
	})
	if t.Failed() {
		return
	}
	// The schema is worth something only if it refuses what must not be there.
	for name, fields := range map[string]string{
		"a name that nobody knows": `{"name":"server","value":"other"}`,
		"a name of a server":       `{"name":"reason","value":"` + canary + `"}`,
		"an address":               `{"name":"handshakeAgeSeconds","value":"192.0.2.7"}`,
		"a value of another field": `{"name":"system","value":"EXIT_ACTIVE"}`,
		"a time of day":            `{"name":"recentCode","value":"2026-12-29T10:00:00Z CONNECTED"}`,
		"something else as well":   `{"name":"system","value":"linux","host":"x"}`,
	} {
		if s.ValidateJSON([]byte(`{"schemaVersion":1,"fields":[`+fields+`],"excluded":[]}`)) == nil {
			t.Errorf("%s fits", name)
		}
	}
}

// What the service can say about itself is in the report as it is. "other" is
// only for what the contract does not know.
func TestReportKnowsTheValuesOfTheContract(t *testing.T) {
	s := readSchema(t)
	words := func(file string, path ...string) []string {
		t.Helper()
		b, err := os.ReadFile("../../packages/contracts/v1/" + file)
		if err != nil {
			t.Fatal(err)
		}
		var at map[string]any
		if err := json.Unmarshal(b, &at); err != nil {
			t.Fatal(err)
		}
		for _, p := range path {
			at = at["properties"].(map[string]any)[p].(map[string]any)
		}
		var out []string
		for _, v := range at["enum"].([]any) {
			out = append(out, v.(string))
		}
		return out
	}
	const status, snapshot = "service-status.schema.json", "snapshot.schema.json"
	synctest.Test(t, func(t *testing.T) {
		for name, values := range map[string][]string{
			"platform": words(status, "platform"), "resolver": words(status, "resolver"), "secretStore": words(status, "secretStore"), "storage": words(status, "storage"),
			"state": words(snapshot, "state"), "mode": words(snapshot, "desired"), "checkDns": words(snapshot, "checks", "dns"),
		} {
			for _, v := range values {
				l := newLab(t)
				var st contracts.ServiceStatus
				snap := state("EXIT_ACTIVE", "DIRECT")
				*map[string]*string{"platform": &st.Platform, "resolver": &st.Resolver, "secretStore": &st.SecretStore, "storage": &st.Storage, "state": &snap.State, "mode": &snap.Desired, "checkDns": &snap.Checks.DNS}[name] = v
				m := l.start(t, Options{Status: func() contracts.ServiceStatus { return st }})
				l.enter(m, snap)
				content, fields := export(t, m)
				if !slices.Equal(fields[name], []string{v}) {
					t.Errorf("%s %s is reported as %v", name, v, fields[name])
				}
				if err := s.ValidateJSON([]byte(content)); err != nil {
					t.Errorf("%s %s: %v", name, v, err)
				}
				if err := m.Stop(); err != nil {
					t.Fatal(err)
				}
			}
		}
	})
}

// The example that people read fits as well.
func TestExampleOfTheReportFitsItsSchema(t *testing.T) {
	b, err := os.ReadFile("../../docs/telemetry.md")
	if err != nil {
		t.Fatal(err)
	}
	found := regexp.MustCompile("(?s)```json\\s(.*?)```").FindSubmatch(b)
	if found == nil {
		t.Fatal("the documentation has no example")
	}
	if err := readSchema(t).ValidateJSON(found[1]); err != nil {
		t.Error(err)
	}
}
