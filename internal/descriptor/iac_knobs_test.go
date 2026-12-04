package descriptor

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	optionsv3 "github.com/grpc-ecosystem/grpc-gateway/v2/protoc-gen-openapiv3/options"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
)

const iacKnobsProto = `
	name: 'knobs.proto'
	package: 'example.v1'
	options < go_package: 'github.com/grpc-ecosystem/grpc-gateway/runtime/internal/example' >
	message_type <
		name: 'Widget'
		field < name: 'kind' label: LABEL_OPTIONAL type: TYPE_STRING number: 1 >
		field < name: 'size' label: LABEL_OPTIONAL type: TYPE_STRING number: 2 >
	>
`

func iacKnobsOf(t *testing.T, reg *Registry, name string) *optionsv3.IacHints {
	t.Helper()
	for _, m := range reg.msgs {
		for _, f := range m.Fields {
			if strings.TrimPrefix(f.FQFN(), ".") != name || f.Options == nil || !proto.HasExtension(f.Options, optionsv3.E_Openapiv3Field) {
				continue
			}
			return proto.GetExtension(f.Options, optionsv3.E_Openapiv3Field).(*optionsv3.JSONSchema).GetIac()
		}
	}
	return nil
}

func loadKnobs(t *testing.T, reg *Registry, yaml string) error {
	t.Helper()
	file := filepath.Join(t.TempDir(), "knobs.yaml")
	if err := os.WriteFile(file, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return reg.LoadIacKnobsFromYAML(file)
}

func TestLoadIacKnobsFromYAMLSetsTheKnobsOnTheField(t *testing.T) {
	reg := NewRegistry()
	loadFile(t, reg, iacKnobsProto)
	err := loadKnobs(t, reg, `
example.v1.Widget.kind:
  examples: ["first", "second"]
  requiredByApi: true
  armFixed: true
  conflictsWith: [size]
  requires:
    - field: size
      equals: 5
  valueRequires:
    - value: BIG
      requires:
        - field: size
          equals: {unit: cm, amount: [1, 2]}
    - value: HUGE
      untestable: needs a real account
    - value: SMALL
      needsNothing: true
`)
	if err != nil {
		t.Fatal(err)
	}
	got := iacKnobsOf(t, reg, "example.v1.Widget.kind")
	want := &optionsv3.IacHints{
		Examples:      []string{`"first"`, `"second"`},
		RequiredByApi: true,
		ArmFixed:      true,
		ConflictsWith: []string{"size"},
		Requires:      []*optionsv3.IacHints_Requires{{Field: "size", Equals: "5"}},
		ValueRequires: []*optionsv3.IacHints_ValueRequires{
			{Value: "BIG", Requires: []*optionsv3.IacHints_Requires{{Field: "size", Equals: `{"amount":[1,2],"unit":"cm"}`}}},
			{Value: "HUGE", Untestable: "needs a real account"},
			{Value: "SMALL", NeedsNothing: true},
		},
	}
	if !proto.Equal(got, want) {
		t.Errorf("knobs = %v, want %v", got, want)
	}
	if iacKnobsOf(t, reg, "example.v1.Widget.size") != nil {
		t.Error("a field that the file does not name got knobs")
	}
}

func TestLoadIacKnobsFromYAMLKeepsAnotherOptionOfTheField(t *testing.T) {
	reg := NewRegistry()
	loadFile(t, reg, iacKnobsProto)
	for _, m := range reg.msgs {
		m.Fields[0].Options = &descriptorpb.FieldOptions{}
		proto.SetExtension(m.Fields[0].Options, optionsv3.E_Openapiv3Field, &optionsv3.JSONSchema{Description: "Kind."})
	}
	if err := loadKnobs(t, reg, "example.v1.Widget.kind:\n  requiredByApi: true\n"); err != nil {
		t.Fatal(err)
	}
	for _, m := range reg.msgs {
		got := proto.GetExtension(m.Fields[0].Options, optionsv3.E_Openapiv3Field).(*optionsv3.JSONSchema)
		if got.GetDescription() != "Kind." || !got.GetIac().GetRequiredByApi() {
			t.Errorf("option = %v, want the description kept and the knob added", got)
		}
	}
}

func TestLoadIacKnobsFromYAMLRejectsABadFile(t *testing.T) {
	for name, tc := range map[string]struct{ yaml, want string }{
		"unknown field":      {"example.v1.Widget.nope:\n  requiredByApi: true\n", "no field example.v1.Widget.nope found"},
		"unknown key":        {"example.v1.Widget.kind:\n  requiredByAPI: true\n", "unknown field"},
		"not a map":          {"- example.v1.Widget.kind\n", "not a YAML map"},
		"json text":          {"example.v1.Widget.kind:\n  requires:\n    - field: size\n      equals: '{\"a\": 1}'\n", "is JSON text"},
		"json text example":  {"example.v1.Widget.kind:\n  examples: ['[1, 2]']\n", "is JSON text"},
		"json text in value": {"example.v1.Widget.kind:\n  valueRequires:\n    - value: A\n      requires:\n        - field: size\n          equals: '{}'\n", "is JSON text"},
	} {
		t.Run(name, func(t *testing.T) {
			reg := NewRegistry()
			loadFile(t, reg, iacKnobsProto)
			err := loadKnobs(t, reg, tc.yaml)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want one that contains %q", err, tc.want)
			}
		})
	}
}

func TestLoadIacKnobsFromYAMLRejectsKnobsInTwoPlaces(t *testing.T) {
	reg := NewRegistry()
	loadFile(t, reg, iacKnobsProto)
	for _, m := range reg.msgs {
		m.Fields[0].Options = nil
		if err := setFieldIacHints(m.Fields[0], &optionsv3.IacHints{RequiredByApi: true}); err != nil {
			t.Fatal(err)
		}
	}
	err := loadKnobs(t, reg, "example.v1.Widget.kind:\n  requiredByApi: true\n")
	if err == nil || !strings.Contains(err.Error(), "knobs in the proto") {
		t.Errorf("error = %v, want one about knobs in the proto", err)
	}
}

func TestLoadIacKnobsFromYAMLAcceptsALeadingDotAndAnEmptyFile(t *testing.T) {
	reg := NewRegistry()
	loadFile(t, reg, iacKnobsProto)
	if err := loadKnobs(t, reg, ""); err != nil {
		t.Errorf("an empty file failed: %v", err)
	}
	if err := loadKnobs(t, reg, ".example.v1.Widget.kind:\n  requiredByApi: true\n"); err != nil {
		t.Fatal(err)
	}
	if got := iacKnobsOf(t, reg, "example.v1.Widget.kind"); !got.GetRequiredByApi() {
		t.Errorf("knobs = %v, want requiredByApi", got)
	}
}

func TestLoadIacKnobsFromYAMLKeepsEveryStringAsAString(t *testing.T) {
	reg := NewRegistry()
	loadFile(t, reg, iacKnobsProto)
	err := loadKnobs(t, reg, `
example.v1.Widget.kind:
  examples:
    - "[ERROR] request failed"
    - "{{alert.status}} {{alertDef.name}}"
  requires:
    - field: size
      equals: "{{alert.status}} [ok]"
`)
	if err != nil {
		t.Fatal(err)
	}
	got := iacKnobsOf(t, reg, "example.v1.Widget.kind")
	wantExamples := []string{`"[ERROR] request failed"`, `"{{alert.status}} {{alertDef.name}}"`}
	if !slices.Equal(got.GetExamples(), wantExamples) {
		t.Errorf("examples = %q, want %q", got.GetExamples(), wantExamples)
	}
	if got.GetRequires()[0].GetEquals() != `"{{alert.status}} [ok]"` {
		t.Errorf("equals = %q, want the string encoded as a JSON string", got.GetRequires()[0].GetEquals())
	}
}

func TestLoadIacKnobsFromYAMLWritesEqualsAnyAsJSONText(t *testing.T) {
	reg := NewRegistry()
	loadFile(t, reg, iacKnobsProto)
	err := loadKnobs(t, reg, `
example.v1.Widget.kind:
  requires:
    - field: size
      equalsAny: [SMALL, 5, {unit: cm}]
  valueRequires:
    - value: BIG
      requires:
        - field: size
          equalsAny: [LARGE, HUGE]
`)
	if err != nil {
		t.Fatal(err)
	}
	got := iacKnobsOf(t, reg, "example.v1.Widget.kind")
	want := &optionsv3.IacHints{
		Requires: []*optionsv3.IacHints_Requires{{Field: "size", EqualsAny: []string{`"SMALL"`, "5", `{"unit":"cm"}`}}},
		ValueRequires: []*optionsv3.IacHints_ValueRequires{
			{Value: "BIG", Requires: []*optionsv3.IacHints_Requires{{Field: "size", EqualsAny: []string{`"LARGE"`, `"HUGE"`}}}},
		},
	}
	if !proto.Equal(got, want) {
		t.Errorf("knobs = %v, want %v", got, want)
	}
}

func TestLoadIacKnobsFromYAMLRejectsEqualsAnyAsJSONText(t *testing.T) {
	reg := NewRegistry()
	loadFile(t, reg, iacKnobsProto)
	err := loadKnobs(t, reg, "example.v1.Widget.kind:\n  requires:\n    - field: size\n      equalsAny: ['{\"a\": 1}', B]\n")
	if err == nil || !strings.Contains(err.Error(), "requires[0].equalsAny[0]") || !strings.Contains(err.Error(), "is JSON text") {
		t.Fatalf("err = %v, want the JSON text error at requires[0].equalsAny[0]", err)
	}
}

func TestLoadIacKnobsFromYAMLSetsUntestable(t *testing.T) {
	reg := NewRegistry()
	loadFile(t, reg, iacKnobsProto)
	if err := loadKnobs(t, reg, `
example.v1.Widget.size:
  untestable: needs a real account
`); err != nil {
		t.Fatal(err)
	}
	got := iacKnobsOf(t, reg, "example.v1.Widget.size")
	if want := (&optionsv3.IacHints{Untestable: "needs a real account"}); !proto.Equal(got, want) {
		t.Errorf("knobs = %v, want %v", got, want)
	}
}
