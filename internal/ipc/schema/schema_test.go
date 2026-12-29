package schema

import (
	"errors"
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
