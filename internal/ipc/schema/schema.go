// Package schema checks messages against the JSON Schemas the desktop app is
// built from. It covers the part of JSON Schema those files use and refuses to
// load a file that uses anything else, so a new keyword cannot be ignored
// silently.
package schema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	contractschemas "github.com/train-cell/cavevpn/packages/contracts"
)

// Command is one entry of the command registry.
type Command struct {
	Name     string
	Kind     string // read | mutate | operation
	Request  *Schema
	Response *Schema
	Example  struct{ Request, Response json.RawMessage }
}

// Event is one entry of the event registry.
type Event struct {
	Name     string
	Terminal bool
	Data     *Schema
}

// Registry holds every command, event and shared schema.
type Registry struct {
	Commands map[string]*Command
	Events   map[string]*Event
	Files    map[string]*Schema // by file name, e.g. "exit.schema.json"
}

// Schema is a compiled schema node.
type Schema struct {
	types    []string
	enum     []any
	constant any
	hasConst bool
	required []string
	props    map[string]*Schema
	closed   bool
	items    *Schema
	anyOf    []*Schema
	minLen   int
	minimum  *float64
	above    *float64
	pattern  *regexp.Regexp
	dateTime bool
	ref      string
	target   *Schema
}

type rawSchema struct {
	Schema               string                `json:"$schema"`
	ID                   string                `json:"$id"`
	Ref                  string                `json:"$ref"`
	Title                string                `json:"title"`
	Description          string                `json:"description"`
	Type                 json.RawMessage       `json:"type"`
	Enum                 []any                 `json:"enum"`
	Const                json.RawMessage       `json:"const"`
	Required             []string              `json:"required"`
	Properties           map[string]*rawSchema `json:"properties"`
	AdditionalProperties *bool                 `json:"additionalProperties"`
	Items                *rawSchema            `json:"items"`
	AnyOf                []*rawSchema          `json:"anyOf"`
	MinLength            int                   `json:"minLength"`
	Minimum              *float64              `json:"minimum"`
	ExclusiveMinimum     *float64              `json:"exclusiveMinimum"`
	Pattern              string                `json:"pattern"`
	Format               string                `json:"format"`
}

// Load compiles the embedded contract files.
func Load() (*Registry, error) {
	reg := &Registry{Commands: map[string]*Command{}, Events: map[string]*Event{}, Files: map[string]*Schema{}}
	entries, err := contractschemas.V1.ReadDir("v1")
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".schema.json") {
			continue
		}
		b, err := contractschemas.V1.ReadFile(path.Join("v1", e.Name()))
		if err != nil {
			return nil, err
		}
		s, err := Compile(b)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", e.Name(), err)
		}
		reg.Files[e.Name()] = s
	}
	b, err := contractschemas.V1.ReadFile("v1/commands.json")
	if err != nil {
		return nil, err
	}
	var doc struct {
		Commands []struct {
			Command  string          `json:"command"`
			Kind     string          `json:"kind"`
			Request  json.RawMessage `json:"request"`
			Response json.RawMessage `json:"response"`
			Example  struct {
				Request  json.RawMessage `json:"request"`
				Response json.RawMessage `json:"response"`
			} `json:"example"`
		} `json:"commands"`
		Events []struct {
			Event    string          `json:"event"`
			Terminal bool            `json:"terminal"`
			Data     json.RawMessage `json:"data"`
		} `json:"events"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, err
	}
	var all []*Schema
	for _, c := range doc.Commands {
		cmd := &Command{Name: c.Command, Kind: c.Kind}
		if cmd.Request, err = Compile(c.Request); err != nil {
			return nil, fmt.Errorf("%s request: %w", c.Command, err)
		}
		if cmd.Response, err = Compile(c.Response); err != nil {
			return nil, fmt.Errorf("%s response: %w", c.Command, err)
		}
		cmd.Example.Request, cmd.Example.Response = c.Example.Request, c.Example.Response
		reg.Commands[c.Command] = cmd
		all = append(all, cmd.Request, cmd.Response)
	}
	for _, ev := range doc.Events {
		s, err := Compile(ev.Data)
		if err != nil {
			return nil, fmt.Errorf("%s data: %w", ev.Event, err)
		}
		reg.Events[ev.Event] = &Event{Name: ev.Event, Terminal: ev.Terminal, Data: s}
		all = append(all, s)
	}
	for _, s := range reg.Files {
		all = append(all, s)
	}
	for _, s := range all {
		if err := s.link(reg.Files); err != nil {
			return nil, err
		}
	}
	return reg, nil
}

// Compile parses one schema. References stay open until Load links them.
func Compile(b []byte) (*Schema, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var r rawSchema
	if err := dec.Decode(&r); err != nil {
		return nil, err
	}
	return build(&r)
}

func build(r *rawSchema) (*Schema, error) {
	s := &Schema{enum: r.Enum, required: r.Required, minLen: r.MinLength, minimum: r.Minimum, above: r.ExclusiveMinimum, ref: r.Ref}
	if len(r.Type) > 0 {
		var one string
		if json.Unmarshal(r.Type, &one) == nil {
			s.types = []string{one}
		} else if err := json.Unmarshal(r.Type, &s.types); err != nil {
			return nil, err
		}
	}
	if len(r.Const) > 0 {
		s.hasConst = true
		if err := json.Unmarshal(r.Const, &s.constant); err != nil {
			return nil, err
		}
	}
	if r.AdditionalProperties != nil {
		s.closed = !*r.AdditionalProperties
	}
	if r.Pattern != "" {
		re, err := regexp.Compile(r.Pattern)
		if err != nil {
			return nil, err
		}
		s.pattern = re
	}
	switch r.Format {
	case "":
	case "date-time":
		s.dateTime = true
	default:
		return nil, fmt.Errorf("unsupported format %q", r.Format)
	}
	var err error
	if r.Properties != nil {
		s.props = map[string]*Schema{}
		for k, v := range r.Properties {
			if s.props[k], err = build(v); err != nil {
				return nil, err
			}
		}
	}
	if r.Items != nil {
		if s.items, err = build(r.Items); err != nil {
			return nil, err
		}
	}
	for _, a := range r.AnyOf {
		c, err := build(a)
		if err != nil {
			return nil, err
		}
		s.anyOf = append(s.anyOf, c)
	}
	return s, nil
}

func (s *Schema) link(files map[string]*Schema) error {
	if s == nil {
		return nil
	}
	if s.ref != "" && s.target == nil {
		t, ok := files[s.ref]
		if !ok {
			return fmt.Errorf("unknown reference %q", s.ref)
		}
		s.target = t
	}
	for _, p := range s.props {
		if err := p.link(files); err != nil {
			return err
		}
	}
	for _, a := range s.anyOf {
		if err := a.link(files); err != nil {
			return err
		}
	}
	return s.items.link(files)
}

// Violation says where a message breaks its schema. It never repeats a value,
// because values can be secrets.
type Violation struct {
	Path string
	Rule string
}

func (v *Violation) Error() string { return v.Path + ": " + v.Rule }

var errTrailing = errors.New("trailing data")

// ValidateJSON decodes b and checks it.
func (s *Schema) ValidateJSON(b []byte) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	var v any
	if err := dec.Decode(&v); err != nil {
		return &Violation{Path: "$", Rule: "json"}
	}
	if _, err := dec.Token(); err != io.EOF {
		return errTrailing
	}
	return s.Validate(v)
}

// Validate checks a decoded value.
func (s *Schema) Validate(v any) error { return s.check(v, "$") }

func (s *Schema) check(v any, at string) error {
	if s.target != nil {
		return s.target.check(v, at)
	}
	if len(s.anyOf) > 0 {
		var first error
		for _, a := range s.anyOf {
			err := a.check(v, at)
			if err == nil {
				return nil
			}
			if first == nil {
				first = err
			}
		}
		return first
	}
	if s.hasConst && !equal(s.constant, v) {
		return &Violation{at, "const"}
	}
	if s.enum != nil {
		ok := false
		for _, e := range s.enum {
			if equal(e, v) {
				ok = true
				break
			}
		}
		if !ok {
			return &Violation{at, "enum"}
		}
	}
	if len(s.types) > 0 {
		ok := false
		for _, t := range s.types {
			if hasType(v, t) {
				ok = true
				break
			}
		}
		if !ok {
			return &Violation{at, "type"}
		}
	}
	switch x := v.(type) {
	case string:
		if s.minLen > 0 && utf8.RuneCountInString(x) < s.minLen {
			return &Violation{at, "minLength"}
		}
		if s.pattern != nil && !s.pattern.MatchString(x) {
			return &Violation{at, "pattern"}
		}
		if s.dateTime {
			if _, err := time.Parse(time.RFC3339Nano, x); err != nil {
				return &Violation{at, "date-time"}
			}
		}
	case float64:
		if s.minimum != nil && x < *s.minimum {
			return &Violation{at, "minimum"}
		}
		if s.above != nil && x <= *s.above {
			return &Violation{at, "exclusiveMinimum"}
		}
	case []any:
		if s.items != nil {
			for i, e := range x {
				if err := s.items.check(e, fmt.Sprintf("%s[%d]", at, i)); err != nil {
					return err
				}
			}
		}
	case map[string]any:
		for _, k := range s.required {
			if _, ok := x[k]; !ok {
				return &Violation{at + "." + k, "required"}
			}
		}
		for k, e := range x {
			p, ok := s.props[k]
			if !ok {
				if s.closed {
					return &Violation{at, "additionalProperties"}
				}
				continue
			}
			if err := p.check(e, at+"."+k); err != nil {
				return err
			}
		}
	}
	return nil
}

func hasType(v any, t string) bool {
	switch t {
	case "object":
		_, ok := v.(map[string]any)
		return ok
	case "array":
		_, ok := v.([]any)
		return ok
	case "string":
		_, ok := v.(string)
		return ok
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "null":
		return v == nil
	case "number":
		_, ok := v.(float64)
		return ok
	case "integer":
		f, ok := v.(float64)
		return ok && f == math.Trunc(f) && math.Abs(f) < 1<<53
	}
	return false
}

func equal(a, b any) bool {
	switch x := a.(type) {
	case nil:
		return b == nil
	case string:
		y, ok := b.(string)
		return ok && x == y
	case float64:
		y, ok := b.(float64)
		return ok && x == y
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	}
	return false
}
