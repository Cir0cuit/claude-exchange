package app

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// Prop is a JSON schema node: the subset the tools need.
type Prop struct {
	Type                 string           `json:"type"`
	Description          string           `json:"description,omitempty"`
	Enum                 []string         `json:"enum,omitempty"`
	Items                *Prop            `json:"items,omitempty"`
	Properties           map[string]*Prop `json:"properties,omitempty"`
	Required             []string         `json:"required,omitempty"`
	Minimum              *int             `json:"minimum,omitempty"`
	Maximum              *int             `json:"maximum,omitempty"`
	AdditionalProperties *bool            `json:"additionalProperties,omitempty"`

	order []string // property names in declaration order, for messages
}

// ToolDef describes one tool for MCP tools/list.
type ToolDef struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description"`
	InputSchema *Prop  `json:"inputSchema"`
	Annotations *Hints `json:"annotations"`
}

// Hints are the MCP tool annotations. All four are always sent, because the
// defaults of a hint that is left out are the worst case. A tool with several
// actions has the hints of its strongest one.
type Hints struct {
	ReadOnly    bool `json:"readOnlyHint"`
	Destructive bool `json:"destructiveHint"`
	Idempotent  bool `json:"idempotentHint"`
	// OpenWorld is false for every tool: they reach nothing but the user's
	// own hosts.
	OpenWorld bool `json:"openWorldHint"`
}

// param declares one argument of a tool or one field of an object.
type param struct {
	name     string
	prop     *Prop
	required bool
}

func str(name, desc string) param {
	return param{name: name, prop: &Prop{Type: "string", Description: desc}}
}

func enum(name, desc string, values ...string) param {
	return param{name: name, prop: &Prop{Type: "string", Description: desc, Enum: values}}
}

func boolean(name, desc string) param {
	return param{name: name, prop: &Prop{Type: "boolean", Description: desc}}
}

func integer(name, desc string, lo, hi int) param {
	return param{name: name, prop: &Prop{Type: "integer", Description: desc, Minimum: &lo, Maximum: &hi}}
}

func strList(name, desc string, values ...string) param {
	return param{name: name, prop: &Prop{Type: "array", Description: desc, Items: &Prop{Type: "string", Enum: values}}}
}

func (p param) req() param { p.required = true; return p }

// object builds an object schema that refuses unknown properties.
func object(desc string, params ...param) *Prop {
	no := false
	o := &Prop{Type: "object", Description: desc, Properties: map[string]*Prop{}, AdditionalProperties: &no}
	for _, p := range params {
		o.Properties[p.name] = p.prop
		o.order = append(o.order, p.name)
		if p.required {
			o.Required = append(o.Required, p.name)
		}
	}
	return o
}

func objList(name, desc string, item *Prop) param {
	return param{name: name, prop: &Prop{Type: "array", Description: desc, Items: item}}
}

func objParam(name string, o *Prop) param { return param{name: name, prop: o} }

// names returns the property names of an object schema in declaration order.
func (p *Prop) names() []string {
	if len(p.order) > 0 {
		return p.order
	}
	keys := make([]string, 0, len(p.Properties))
	for k := range p.Properties {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// validateObject checks args against an object schema and returns them
// normalised: strings, bools, ints, []string, []map[string]any and
// map[string]any. A JSON null counts as an absent argument.
func validateObject(where string, schema *Prop, args map[string]any) (map[string]any, error) {
	out := map[string]any{}
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := args[k]
		prop, ok := schema.Properties[k]
		if !ok {
			accepted := "none"
			if n := schema.names(); len(n) > 0 {
				accepted = strings.Join(n, ", ")
			}
			return nil, fmt.Errorf("unknown argument %q for %s; accepted: %s", short(k), where, accepted)
		}
		if v == nil {
			continue
		}
		nv, err := validateValue(k, prop, v)
		if err != nil {
			return nil, err
		}
		out[k] = nv
	}
	for _, k := range schema.Required {
		if _, ok := out[k]; !ok {
			return nil, fmt.Errorf("%s needs the argument %q (%s)", where, k, schema.Properties[k].Description)
		}
	}
	return out, nil
}

func validateValue(name string, p *Prop, v any) (any, error) {
	switch p.Type {
	case "string":
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("argument %q must be a string, got %s", name, describe(v))
		}
		if len(p.Enum) > 0 && !contains(p.Enum, s) {
			return nil, fmt.Errorf("unknown %s %q; use one of: %s", name, short(s), strings.Join(p.Enum, ", "))
		}
		return s, nil
	case "boolean":
		b, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("argument %q must be true or false, got %s", name, describe(v))
		}
		return b, nil
	case "integer":
		n, ok := toInt(v)
		if !ok {
			return nil, fmt.Errorf("argument %q must be a whole number, got %s", name, describe(v))
		}
		if (p.Minimum != nil && n < *p.Minimum) || (p.Maximum != nil && n > *p.Maximum) {
			if p.Maximum == nil || *p.Maximum >= 1<<30 {
				return nil, fmt.Errorf("argument %q must be at least %d, got %d", name, *p.Minimum, n)
			}
			return nil, fmt.Errorf("argument %q must be between %d and %d, got %d", name, *p.Minimum, *p.Maximum, n)
		}
		return n, nil
	case "array":
		var list []any
		switch x := v.(type) {
		case []any:
			list = x
		case []string:
			for _, s := range x {
				list = append(list, s)
			}
		case string:
			if p.Items.Type != "string" {
				return nil, fmt.Errorf("argument %q must be an array, got %s", name, describe(v))
			}
			list = []any{x} // one value where a list was expected
		default:
			return nil, fmt.Errorf("argument %q must be an array, got %s", name, describe(v))
		}
		if p.Items.Type == "string" {
			out := []string{}
			for _, e := range list {
				s, err := validateValue(name, p.Items, e)
				if err != nil {
					return nil, err
				}
				out = append(out, s.(string))
			}
			return out, nil
		}
		out := []map[string]any{}
		for i, e := range list {
			m, err := validateValue(fmt.Sprintf("%s[%d]", name, i), p.Items, e)
			if err != nil {
				return nil, err
			}
			out = append(out, m.(map[string]any))
		}
		return out, nil
	case "object":
		m, ok := v.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("argument %q must be an object, got %s", name, describe(v))
		}
		return validateObject(fmt.Sprintf("argument %q", name), p, m)
	}
	return nil, fmt.Errorf("argument %q has an unsupported schema type %q", name, p.Type)
}

func toInt(v any) (int, bool) {
	switch x := v.(type) {
	case int:
		return x, true
	case int64:
		return int(x), true
	case float64:
		if x != math.Trunc(x) || math.Abs(x) > 1e9 {
			return 0, false
		}
		return int(x), true
	case json.Number:
		if n, err := strconv.Atoi(string(x)); err == nil {
			return n, true
		}
		// 5.0 and 1e2 are whole numbers in JSON Schema too.
		f, err := x.Float64()
		if err != nil {
			return 0, false
		}
		return toInt(f)
	}
	return 0, false
}

func describe(v any) string {
	switch x := v.(type) {
	case string:
		return fmt.Sprintf("the text %q", short(x))
	case bool:
		return fmt.Sprintf("%t", x)
	case float64, int, int64, json.Number:
		return fmt.Sprintf("the number %v", x)
	case []any, []string:
		return "an array"
	case map[string]any:
		return "an object"
	}
	return fmt.Sprintf("a %T", v)
}

func short(s string) string {
	if r := []rune(s); len(r) > 80 {
		return string(r[:77]) + "..."
	}
	return s
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// request is one call of a tool: its arguments and the way it came in.
type request struct {
	args
	from caller
}

// args gives typed access to validated arguments.
type args map[string]any

func (a args) str(k string) string {
	s, _ := a[k].(string)
	return strings.TrimSpace(s)
}

// raw returns a string argument without trimming (memory bodies, notes).
func (a args) raw(k string) string {
	s, _ := a[k].(string)
	return s
}

func (a args) flag(k string) bool {
	b, _ := a[k].(bool)
	return b
}

func (a args) num(k string) int {
	n, _ := a[k].(int)
	return n
}

func (a args) list(k string) []string {
	l, _ := a[k].([]string)
	return l
}

func (a args) has(k string) bool {
	_, ok := a[k]
	return ok
}
