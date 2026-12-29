package schema

import (
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/train-cell/cavevpn/internal/contracts"
)

func TestEveryExampleMatchesItsOwnSchema(t *testing.T) {
	reg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.Commands) != len(contracts.CommandKind) {
		t.Fatalf("registry has %d commands, generated types have %d", len(reg.Commands), len(contracts.CommandKind))
	}
	for name, c := range reg.Commands {
		if c.Kind != contracts.CommandKind[name] {
			t.Errorf("%s: kind %q differs from generated %q", name, c.Kind, contracts.CommandKind[name])
		}
		if err := c.Request.ValidateJSON(c.Example.Request); err != nil {
			t.Errorf("%s request example: %v", name, err)
		}
		if err := c.Response.ValidateJSON(c.Example.Response); err != nil {
			t.Errorf("%s response example: %v", name, err)
		}
	}
}

func TestBadPayloadsAreRefusedWithoutRepeatingThem(t *testing.T) {
	reg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, cmd, payload, rule string }{
		{"missing field", "connection.connect", `{}`, "required"},
		{"unknown field", "connection.connect", `{"profileId":"p","shell":"SECRETVALUE"}`, "additionalProperties"},
		{"wrong type", "connection.connect", `{"profileId":7}`, "type"},
		{"empty string", "connection.connect", `{"profileId":""}`, "minLength"},
		{"outside enum", "connection.pause", `{"minutes":6}`, "enum"},
		{"fraction for integer", "exceptions.add", `{"domain":"a.example","includeSubdomains":true,"categories":["ads"],"minutes":1.5}`, "type"},
		{"below minimum", "exceptions.add", `{"domain":"a.example","includeSubdomains":true,"categories":["ads"],"minutes":0}`, "minimum"},
		{"category outside scope", "exceptions.add", `{"domain":"a.example","includeSubdomains":true,"categories":["malware"],"minutes":5}`, "enum"},
		{"nested schema", "profiles.save", `{"profile":{"profileId":"p"}}`, "required"},
		{"path outside the closed list", "gatewayAdmin.request", `{"sessionId":"s","method":"GET","path":"/v1/../x"}`, "pattern"},
		{"not an object", "core.snapshot", `[]`, "type"},
		{"not json", "core.snapshot", `{`, "json"},
	} {
		err := reg.Commands[tc.cmd].Request.ValidateJSON([]byte(tc.payload))
		var v *Violation
		if !errors.As(err, &v) || v.Rule != tc.rule {
			t.Errorf("%s: got %v, want rule %s", tc.name, err, tc.rule)
		}
		if err != nil && strings.Contains(err.Error(), "SECRETVALUE") {
			t.Errorf("%s: the error repeats the value", tc.name)
		}
	}
	if err := reg.Commands["core.snapshot"].Request.ValidateJSON([]byte(`{} {}`)); err == nil {
		t.Error("trailing data was accepted")
	}
}

func TestExclusiveMinimum(t *testing.T) {
	s, err := Compile([]byte(`{"type":"number","exclusiveMinimum":0}`))
	if err != nil {
		t.Fatal(err)
	}
	for in, ok := range map[string]bool{"0": false, "-1": false, "0.001": true, "7": true} {
		if err := s.ValidateJSON([]byte(in)); (err == nil) != ok {
			t.Errorf("%s gives %v", in, err)
		}
	}
}

func TestUnknownKeywordFailsToLoad(t *testing.T) {
	if _, err := Compile([]byte(`{"type":"string","maxLength":3}`)); err == nil {
		t.Fatal("a keyword this package does not know must not be ignored")
	}
}

// A measurement has no place for a name, an address or the text of an error.
func TestMeasurementsTakeOnlyKnownWords(t *testing.T) {
	b, err := os.ReadFile("../../../packages/contracts/v1/metric.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	s, err := Compile(b)
	if err != nil {
		t.Fatal(err)
	}
	const good = `{"name":"vpn_probe_failures_total","value":1,"unit":"count","at":"2027-01-01T00:00:00Z","labels":{"family":"v4","outcome":"error"}}`
	if err := s.ValidateJSON([]byte(good)); err != nil {
		t.Fatalf("a good one is refused: %v", err)
	}
	for name, c := range map[string][2]string{
		"unknown label":        {`"family":"v4"`, `"server":"athens"`},
		"address as a value":   {`"v4"`, `"192.0.2.7"`},
		"raw error as a value": {`"error"`, `"dial udp: no route to host"`},
		"raw error beside it":  {`"value":1`, `"value":1,"error":"dial udp: no route to host"`},
		"unknown name":         {`vpn_probe_failures_total`, `vpn_visited_sites_total`},
	} {
		bad := strings.Replace(good, c[0], c[1], 1)
		if bad == good {
			t.Fatalf("%s: nothing was changed", name)
		}
		if s.ValidateJSON([]byte(bad)) == nil {
			t.Errorf("%s is accepted", name)
		}
	}

	// The answer that the window gets has the same closed list.
	reg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	one, all := reg.Files["metric.schema.json"].props["labels"], reg.Files["metric-summary.schema.json"].props["series"].items.props["labels"]
	if !one.closed || !reflect.DeepEqual(one, all) {
		t.Error("a summary and a single measurement allow different labels")
	}
}
