package telemetry

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/explain"
)

const (
	keepCodes   = 10 * time.Minute
	keepPreview = 10 * time.Minute
	mostPreview = 4
	reportName  = "cavevpn-diagnostics.json"
)

// excluded tells the person what a report never contains.
var excluded = []string{"ip-addresses", "domains", "keys", "network-names", "file-paths", "server-names", "locations"}

// field is one line of the report. Its check decides which values may appear.
// A value that fails it is replaced, so a mistake elsewhere cannot leak text.
type field struct {
	name  string
	value string
	check func(string) bool
}

func oneOf(values ...string) func(string) bool {
	return func(v string) bool { return slices.Contains(values, v) }
}

func number(v string) bool {
	f, err := strconv.ParseFloat(v, 64)
	return err == nil && len(v) <= 20 && f >= -1e15 && f <= 1e15
}

// version allows digits, dots and a short lowercase suffix such as -rc1.
func version(v string) bool {
	if v == "" || len(v) > 24 || v[0] < '0' || v[0] > '9' {
		return false
	}
	for _, c := range v {
		if (c < '0' || c > '9') && (c < 'a' || c > 'z') && c != '.' && c != '-' && c != '+' {
			return false
		}
	}
	return true
}

var (
	yesNo    = oneOf("yes", "no")
	checks   = oneOf("pass", "fail", "pending", "unknown", "unsupported")
	category = oneOf("ads", "trackers", "phishing", "malware", "personal")
)

type preview struct {
	id      string
	until   time.Duration
	content string
}

type previews struct{ kept []preview }

func (p *previews) prune(now time.Duration) {
	p.kept = slices.DeleteFunc(p.kept, func(v preview) bool { return now >= v.until })
}

func (p *previews) add(content string, now time.Duration) string {
	p.prune(now)
	if len(p.kept) == mostPreview {
		p.kept = slices.Delete(p.kept, 0, 1)
	}
	id := "diag-" + rand.Text()
	p.kept = append(p.kept, preview{id, now + keepPreview, content})
	return id
}

func (p *previews) get(id string, now time.Duration) (string, bool) {
	p.prune(now)
	for _, v := range p.kept {
		if v.id == id {
			return v.content, true
		}
	}
	return "", false
}

func yes(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func amount(v *float64) string {
	if v == nil {
		return "unknown"
	}
	return strconv.FormatFloat(tidy(*v), 'f', -1, 64)
}

// report collects the fields. The caller holds the lock.
func (r *recorder) report(status *contracts.ServiceStatus, history bool, codes bool, now moment) []field {
	numberOrUnknown := func(v string) bool { return v == "unknown" || number(v) }
	out := []field{
		{"system", runtime.GOOS, oneOf("linux", "darwin", "windows")},
		{"processor", runtime.GOARCH, oneOf("amd64", "arm64")},
		{"historyEnabled", yes(history), yesNo},
	}
	if s := status; s != nil {
		out = append(out,
			field{"agentVersion", s.AgentVersion, version},
			field{"platform", s.Platform, oneOf("windows-x64", "macos-arm64", "macos-x64", "linux-x64", "linux-arm64", "lab")},
			field{"resolver", s.Resolver, oneOf("running", "stopped", "port-in-use", "missing")},
			field{"secretStore", s.SecretStore, oneOf("ready", "locked", "unavailable")},
			field{"storage", s.Storage, oneOf("ok", "full", "read-only")},
			field{"managedByOther", yes(s.ManagedByOther), yesNo},
		)
	}
	if s := r.snapshot; s != nil {
		out = append(out,
			field{"state", s.State, oneOf("OFF", "LOCAL_FILTERS", "PAUSED", "RECOVERING", "DISCONNECTING", "CONNECTING",
				"CHECKING", "HOME_ACTIVE", "EXIT_ACTIVE", "DEGRADED", "BLOCKED", "ERROR")},
			field{"mode", s.Desired, oneOf("OFF", "LOCAL_FILTERS", "DIRECT", "HOME_GATEWAY", "GATEWAY_EXIT")},
			field{"checkTunnel", s.Checks.Tunnel, checks},
			field{"checkDns", s.Checks.DNS, checks},
			field{"checkEgressV4", s.Checks.EgressV4, checks},
			field{"checkEgressV6", s.Checks.EgressV6, checks},
			field{"checkBlock", s.Checks.Block, checks},
			field{"changeWaiting", yes(s.PendingConfirmation != nil), yesNo},
		)
		if s.ReasonCode != nil {
			out = append(out, field{"reason", known(*s.ReasonCode), explain.Has})
		}
		for _, c := range s.FiltersActive {
			out = append(out, field{"filter", c, category})
		}
	}
	if s := r.session; s != nil {
		var sum contracts.MetricSummary
		r.sessionChart().fill(&sum)
		total := func(ids ...uint8) string {
			var v float64
			for _, id := range ids {
				for _, row := range s.track.rows {
					v += row.cells[at(id)].Sum
				}
			}
			return amount(&v)
		}
		out = append(out,
			field{"sessionMinutes", amount(ptr((now.mono - s.started.mono).Minutes())), number},
			field{"handshakeAgeSeconds", amount(s.age), numberOrUnknown},
			field{"reconnects", total(14, 15, 16), number},
			field{"failedChecks", total(22, 23, 24, 25), number},
			field{"latencyP50Ms", amount(sum.Latency.P50Ms), numberOrUnknown},
			field{"latencyP95Ms", amount(sum.Latency.P95Ms), numberOrUnknown},
			field{"latencySamples", strconv.FormatInt(sum.Latency.SampleCount, 10), number},
			field{"dnsCounted", yes(sum.DNS.Available), yesNo},
		)
	}
	if codes {
		for _, e := range r.prune(now) {
			// How long ago, not when: a time of day says something about the
			// person and nothing about the fault.
			ago := fmt.Sprintf("%ds ", int(now.wall.Sub(e.At).Seconds()))
			text := ago + e.Code
			if e.Reason != "" {
				text += " " + e.Reason
			}
			// Built from fixed codes and a number just above.
			out = append(out, field{"recentCode", text, func(string) bool { return true }})
		}
	}
	for i := range out {
		if !out[i].check(out[i].value) {
			out[i].value = "other"
		}
	}
	return out
}

func (m *Module) preview(includeCodes bool, now moment) contracts.DiagnosticsPreview {
	var status *contracts.ServiceStatus
	if m.options.Status != nil {
		status = ptr(m.options.Status())
	}
	history := m.host.Preferences().HistoryEnabled
	m.mu.Lock()
	defer m.mu.Unlock()
	fields := m.recorder.report(status, history, includeCodes, now)
	shown := make([]contracts.DiagnosticsPreviewFieldsItem, len(fields))
	for i, f := range fields {
		shown[i] = contracts.DiagnosticsPreviewFieldsItem{Name: f.name, Value: f.value}
	}
	content, err := json.MarshalIndent(struct {
		SchemaVersion int                                      `json:"schemaVersion"`
		Fields        []contracts.DiagnosticsPreviewFieldsItem `json:"fields"`
		Excluded      []string                                 `json:"excluded"`
	}{1, shown, excluded}, "", "  ")
	if err != nil {
		content = []byte("{}")
	}
	id := m.previews.add(string(content)+"\n", now.mono)
	return contracts.DiagnosticsPreview{
		PreviewID: id, ExpiresAt: stamp(now.wall.Add(keepPreview)), Fields: shown,
		Excluded: excluded, ByteSize: int64(len(content) + 1),
	}
}

func (m *Module) saved(id string, now moment) (contracts.DiagnosticsSaveResponse, *agentapi.Error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	content, ok := m.previews.get(id, now.mono)
	if !ok {
		return contracts.DiagnosticsSaveResponse{}, &agentapi.Error{Code: "NOT_FOUND", NextAction: "preview-again"}
	}
	return contracts.DiagnosticsSaveResponse{FileName: reportName, Content: content}, nil
}
