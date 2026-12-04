package descriptor

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	optionsv3 "github.com/grpc-ecosystem/grpc-gateway/v2/protoc-gen-openapiv3/options"
	"go.yaml.in/yaml/v3"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
)

// LoadIacKnobsFromYAML reads a file of Terraform test knobs and sets them on the fields it names, as if
// the proto had written them in `openapiv3_field.iac`. It must run after the protos are loaded.
//
// The file is a YAML map. Each key is the full name of a field, for example
// `com.example.v1.Widget.kind`. Each value is the IacHints message of that field. A value of
// `equals`, `equalsAny`, and `examples` is written as YAML: the generator turns it into the JSON
// text that the proto form holds.
//
//	com.example.v1.Widget.kind:
//	  valueRequires:
//	    - value: BIG
//	      requires:
//	        - field: size
//	          equals: {unit: cm, amount: 5}
//	        - field: color
//	          equalsAny: [RED, BLUE]
//	    - value: HUGE
//	      untestable: needs a real account
//	    - value: SMALL
//	      needsNothing: true
//	com.example.v1.Widget.bucket:
//	  untestable: needs a real bucket
//
// The load fails for a name that is not a field, an unknown key, a field that also has knobs in the
// proto, and a value of `equals` or `examples` that is JSON text instead of YAML.
func (r *Registry) LoadIacKnobsFromYAML(file string) error {
	contents, err := os.ReadFile(file)
	if err != nil {
		return fmt.Errorf("failed to read iac knobs from %q: %w", file, err)
	}
	knobs, err := parseIacKnobs(contents)
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	return r.registerIacKnobs(knobs)
}

func parseIacKnobs(contents []byte) (map[string]*optionsv3.IacHints, error) {
	var raw map[string]map[string]any
	if err := yaml.Unmarshal(contents, &raw); err != nil {
		return nil, fmt.Errorf("the file is not a YAML map of field name to knobs: %w", err)
	}
	knobs := make(map[string]*optionsv3.IacHints, len(raw))
	for name, value := range raw {
		name = strings.TrimPrefix(name, ".")
		if err := knobsToJSONText(value); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		b, err := json.Marshal(value)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		hints := &optionsv3.IacHints{}
		if err := (protojson.UnmarshalOptions{DiscardUnknown: false}).Unmarshal(b, hints); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		knobs[name] = hints
	}
	return knobs, nil
}

// knobsToJSONText turns the YAML values of `examples`, `equals`, and `equalsAny` into the JSON text
// that IacHints holds. A string that is JSON text of an object or a list is refused: it would be encoded twice.
func knobsToJSONText(hints map[string]any) error {
	if examples, ok := hints["examples"].([]any); ok {
		for i, example := range examples {
			text, err := jsonText(example)
			if err != nil {
				return fmt.Errorf("examples[%d]: %w", i, err)
			}
			examples[i] = text
		}
	}
	if err := requiresToJSONText(hints["requires"], "requires"); err != nil {
		return err
	}
	entries, _ := firstOf(hints, "valueRequires", "value_requires").([]any)
	for i, entry := range entries {
		if m, ok := entry.(map[string]any); ok {
			if err := requiresToJSONText(m["requires"], fmt.Sprintf("valueRequires[%d].requires", i)); err != nil {
				return err
			}
		}
	}
	return nil
}

func requiresToJSONText(list any, where string) error {
	entries, _ := list.([]any)
	for i, entry := range entries {
		m, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		if equals, set := m["equals"]; set {
			text, err := jsonText(equals)
			if err != nil {
				return fmt.Errorf("%s[%d].equals: %w", where, i, err)
			}
			m["equals"] = text
		}
		for _, key := range []string{"equalsAny", "equals_any"} {
			values, _ := m[key].([]any)
			for j, value := range values {
				text, err := jsonText(value)
				if err != nil {
					return fmt.Errorf("%s[%d].%s[%d]: %w", where, i, key, j, err)
				}
				values[j] = text
			}
		}
	}
	return nil
}

func firstOf(m map[string]any, keys ...string) any {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			return v
		}
	}
	return nil
}

func jsonText(v any) (string, error) {
	if s, ok := v.(string); ok {
		if t := strings.TrimSpace(s); (strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[")) && json.Valid([]byte(t)) {
			return "", fmt.Errorf("%q is JSON text. Write the value as YAML, not as a string", s)
		}
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func (r *Registry) registerIacKnobs(knobs map[string]*optionsv3.IacHints) error {
	fields := map[string]*Field{}
	for _, m := range r.msgs {
		for _, f := range m.Fields {
			fields[strings.TrimPrefix(f.FQFN(), ".")] = f
		}
	}
	names := make([]string, 0, len(knobs))
	for name := range knobs {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		field, ok := fields[name]
		if !ok {
			return fmt.Errorf("no field %s found. Use the full name of a proto field, for example com.example.v1.Widget.kind", name)
		}
		if err := setFieldIacHints(field, knobs[name]); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}

// setFieldIacHints writes the knobs into the openapiv3_field option of the field, so the generator
// reads them like knobs from the proto. It adds no other option.
func setFieldIacHints(field *Field, hints *optionsv3.IacHints) error {
	if field.Options == nil {
		field.Options = &descriptorpb.FieldOptions{}
	}
	schema := &optionsv3.JSONSchema{}
	if proto.HasExtension(field.Options, optionsv3.E_Openapiv3Field) {
		existing, ok := proto.GetExtension(field.Options, optionsv3.E_Openapiv3Field).(*optionsv3.JSONSchema)
		if !ok {
			return fmt.Errorf("the openapiv3_field option has an unexpected type")
		}
		if existing.GetIac() != nil {
			return fmt.Errorf("the field has iac knobs in the proto. Keep them in one place")
		}
		schema = existing
	}
	schema.Iac = hints
	proto.SetExtension(field.Options, optionsv3.E_Openapiv3Field, schema)
	return nil
}
