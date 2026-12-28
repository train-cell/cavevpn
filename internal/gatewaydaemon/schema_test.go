package gatewaydaemon_test

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// operation is one entry of the public description of the API.
type operation struct {
	method, path, request, answer string
	status                        int
	example                       string
}

var (
	defs     map[string]any
	spec     []operation
	specOnce sync.Once
	// samples collects one real answer per shape, to refresh the examples of
	// the description: CAVEVPN_API_SAMPLES=file go test ./internal/gatewaydaemon
	samples   = map[string]json.RawMessage{}
	samplesMu sync.Mutex
)

func loadSpec() {
	raw, err := os.ReadFile("../../api/gateway-api.schema.json")
	if err != nil {
		panic(err)
	}
	var s struct {
		Defs map[string]any `json:"$defs"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		panic(err)
	}
	defs = s.Defs
	raw, err = os.ReadFile("../../api/openapi.yaml")
	if err != nil {
		panic(err)
	}
	var (
		onPath   = regexp.MustCompile(`^  (/v1/[^:]+):$`)
		onMethod = regexp.MustCompile(`^    (get|post|put|delete):$`)
		onStatus = regexp.MustCompile(`^        "(\d+)":$`)
		onShape  = regexp.MustCompile(`#/\$defs/(\w+)`)
		path     string
		at       = -1
	)
	for line := range strings.Lines(string(raw)) {
		line = strings.TrimRight(line, "\n")
		if m := onPath.FindStringSubmatch(line); m != nil {
			path = m[1]
			continue
		}
		if m := onMethod.FindStringSubmatch(line); m != nil && path != "" {
			spec = append(spec, operation{method: strings.ToUpper(m[1]), path: path})
			at = len(spec) - 1
			continue
		}
		if at < 0 {
			continue
		}
		if m := onStatus.FindStringSubmatch(line); m != nil {
			fmt.Sscan(m[1], &spec[at].status)
		}
		if m := onShape.FindStringSubmatch(line); m != nil {
			if spec[at].status == 0 {
				spec[at].request = m[1]
			} else {
				spec[at].answer = m[1]
			}
		}
		if e, ok := strings.CutPrefix(strings.TrimSpace(line), "example: "); ok && spec[at].answer != "" {
			spec[at].example = e
		}
	}
}

func find(method, path string) *operation {
	specOnce.Do(loadSpec)
	path, _, _ = strings.Cut(path, "?")
	for i := range spec {
		// A fixed path wins over one with an id, as in the server.
		if spec[i].method == method && spec[i].path == path {
			return &spec[i]
		}
	}
	for i := range spec {
		p := "^" + strings.ReplaceAll(regexp.QuoteMeta(spec[i].path), `\{id\}`, `[^/]+`) + "$"
		if spec[i].method == method && regexp.MustCompile(p).MatchString(path) {
			return &spec[i]
		}
	}
	return nil
}

// conforms checks a real answer against the public description. Every request
// of every test goes through here.
func conforms(t testing.TB, method, path string, status int, body []byte) {
	t.Helper()
	op := find(method, path)
	shape := "Problem"
	if status < 400 {
		if op == nil {
			t.Errorf("%s %s answers but is not described", method, path)
			return
		}
		if shape = op.answer; shape == "" {
			return
		}
		if status != op.status {
			t.Errorf("%s %s answers %d, described is %d", method, path, status, op.status)
		}
	}
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		t.Errorf("%s %s: %v: %s", method, path, err, body)
		return
	}
	for _, e := range check(map[string]any{"$ref": "#/$defs/" + shape}, v, shape) {
		t.Errorf("%s %s: %s", method, path, e)
	}
	if status < 400 {
		samplesMu.Lock()
		defer samplesMu.Unlock()
		if len(body) > len(samples[shape]) && len(body) < 6000 {
			samples[shape] = body
		}
	}
}

// check supports exactly the keywords the description uses and fails on any
// other, so that nothing is skipped in silence.
func check(schema map[string]any, v any, at string) (bad []string) {
	fail := func(format string, a ...any) { bad = append(bad, at+": "+fmt.Sprintf(format, a...)) }
	object, _ := v.(map[string]any)
	list, _ := v.([]any)
	n, isNumber := v.(float64)
	for key, want := range schema {
		switch key {
		case "description", "required", "additionalProperties":
		case "$ref":
			name := strings.TrimPrefix(want.(string), "#/$defs/")
			d, ok := defs[name].(map[string]any)
			if !ok {
				fail("unknown shape %s", name)
				continue
			}
			bad = append(bad, check(d, v, at)...)
		case "anyOf":
			var all []string
			ok := false
			for _, s := range want.([]any) {
				e := check(s.(map[string]any), v, at)
				ok = ok || len(e) == 0
				all = append(all, e...)
			}
			if !ok {
				bad = append(bad, all...)
			}
		case "enum":
			if !slices.Contains(want.([]any), v) {
				fail("%v is not in the list", v)
			}
		case "const":
			if v != want {
				fail("%v instead of %v", v, want)
			}
		case "minimum":
			if isNumber && n < want.(float64) {
				fail("%v is too small", n)
			}
		case "maximum":
			if isNumber && n > want.(float64) {
				fail("%v is too large", n)
			}
		case "format":
			if s, ok := v.(string); ok && want == "date-time" {
				if _, err := time.Parse(time.RFC3339, s); err != nil {
					fail("%q is no time", s)
				}
			}
		case "type":
			kinds, ok := want.([]any)
			if !ok {
				kinds = []any{want}
			}
			is := map[string]bool{"null": v == nil, "object": object != nil, "array": list != nil, "number": isNumber, "integer": isNumber && n == math.Trunc(n)}
			_, is["string"] = v.(string)
			_, is["boolean"] = v.(bool)
			if !slices.ContainsFunc(kinds, func(k any) bool { return is[k.(string)] }) {
				fail("%v is no %v", v, want)
			}
		case "items":
			for i, x := range list {
				bad = append(bad, check(want.(map[string]any), x, fmt.Sprintf("%s[%d]", at, i))...)
			}
		case "properties":
			props := want.(map[string]any)
			for k, x := range object {
				if p, ok := props[k].(map[string]any); ok {
					bad = append(bad, check(p, x, at+"."+k)...)
				} else if more, ok := schema["additionalProperties"].(bool); ok && !more {
					fail("%s is not described", k)
				}
			}
			if need, ok := schema["required"].([]any); ok && object != nil {
				for _, k := range need {
					if _, ok := object[k.(string)]; !ok {
						fail("%s is missing", k)
					}
				}
			}
		default:
			fail("the check does not know %s", key)
		}
	}
	return bad
}

func TestDescriptionHasValidExamples(t *testing.T) {
	if os.Getenv("CAVEVPN_API_SAMPLES") != "" {
		t.Skip("the examples are being replaced")
	}
	specOnce.Do(loadSpec)
	for _, op := range spec {
		if op.answer == "" {
			continue
		}
		var v any
		if err := json.Unmarshal([]byte(op.example), &v); err != nil {
			t.Errorf("%s %s has no example: %v", op.method, op.path, err)
			continue
		}
		for _, e := range check(map[string]any{"$ref": "#/$defs/" + op.answer}, v, op.answer) {
			t.Errorf("%s %s: %s", op.method, op.path, e)
		}
	}
	if len(check(defs["Settings"].(map[string]any), map[string]any{"label": 1.0, "x": true}, "")) < 3 {
		t.Error("the check finds nothing")
	}
}

func TestMain(m *testing.M) {
	code := m.Run()
	if to := os.Getenv("CAVEVPN_API_SAMPLES"); to != "" && code == 0 {
		b, err := json.MarshalIndent(samples, "", " ")
		if err == nil {
			err = os.WriteFile(to, b, 0o600)
		}
		if err != nil {
			fmt.Println(err)
			code = 1
		}
	}
	os.Exit(code)
}
