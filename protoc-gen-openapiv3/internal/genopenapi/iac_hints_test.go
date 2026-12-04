package genopenapi

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/grpc-ecosystem/grpc-gateway/v2/internal/descriptor"
	options "github.com/grpc-ecosystem/grpc-gateway/v2/protoc-gen-openapiv3/options"
	"google.golang.org/genproto/googleapis/api/visibility"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/pluginpb"
)

func withIac(hints *options.IacHints) *options.JSONSchema {
	return &options.JSONSchema{Iac: hints}
}

func marshalIacExtension(t *testing.T, schema *OpenAPIV3SchemaRef) string {
	t.Helper()
	value := extension(schema, iacExtension)
	if value == nil {
		return ""
	}
	b, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("json.Marshal(%s): %v", iacExtension, err)
	}
	return string(b)
}

// iacMessage returns a message that owns the fields, the way the registry
// links them.
func iacMessage(fields ...*descriptor.Field) *descriptor.Message {
	message := &descriptor.Message{
		DescriptorProto: &descriptorpb.DescriptorProto{Name: proto.String("Thing")},
		File: &descriptor.File{FileDescriptorProto: &descriptorpb.FileDescriptorProto{
			Package: proto.String("example.v1"),
		}},
		Fields: fields,
	}
	for _, field := range fields {
		field.Message = message
	}
	return message
}

func inOneof(field *descriptor.Field) *descriptor.Field {
	field.OneofIndex = proto.Int32(0)
	return field
}

func TestIacHints_AllKnobsAreEmittedInCamelCase(t *testing.T) {
	field := makeFieldWithExtension("query_text", descriptorpb.FieldDescriptorProto_TYPE_STRING, withIac(&options.IacHints{
		Examples:      []string{`"source logs | limit 1"`, `"source logs | limit 2"`},
		RequiredByApi: true,
		ConflictsWith: []string{"legacy_query"},
		Requires: []*options.IacHints_Requires{
			{Field: "product_type", Equals: `"apm"`},
			{Field: "service_name"},
		},
		ArmFixed: true,
	}))
	want := `{"armFixed":true,"conflictsWith":["legacyQuery"],` +
		`"examples":["source logs | limit 1","source logs | limit 2"],` +
		`"requiredByApi":true,` +
		`"requires":[{"equals":"apm","field":"productType"},{"field":"serviceName"}]}`
	for builder, schema := range buildWithBothBuilders(t, field, nil, nil) {
		if got := marshalIacExtension(t, schema); got != want {
			t.Errorf("%s: %s = %s, want %s", builder, iacExtension, got, want)
		}
	}
}

func TestIacHints_UntestableIsEmitted(t *testing.T) {
	field := makeFieldWithExtension("gcs", descriptorpb.FieldDescriptorProto_TYPE_STRING, withIac(&options.IacHints{
		Untestable: "needs a Google Cloud Storage bucket",
	}))
	want := `{"untestable":"needs a Google Cloud Storage bucket"}`
	for builder, schema := range buildWithBothBuilders(t, field, nil, nil) {
		if got := marshalIacExtension(t, schema); got != want {
			t.Errorf("%s: %s = %s, want %s", builder, iacExtension, got, want)
		}
	}
}

func TestIacHints_OnlySetKnobsAreEmitted(t *testing.T) {
	field := makeFieldWithExtension("name", descriptorpb.FieldDescriptorProto_TYPE_STRING, withIac(&options.IacHints{RequiredByApi: true}))
	for builder, schema := range buildWithBothBuilders(t, field, nil, nil) {
		if got, want := marshalIacExtension(t, schema), `{"requiredByApi":true}`; got != want {
			t.Errorf("%s: %s = %s, want %s", builder, iacExtension, got, want)
		}
	}
}

func TestIacHints_ExampleKeepsLargeNumbersAndObjects(t *testing.T) {
	field := makeFieldWithExtension("id", descriptorpb.FieldDescriptorProto_TYPE_STRING, withIac(&options.IacHints{
		Examples: []string{`{"cpu": {"color": "#ff0000"}}`, `12345678901234567890`},
	}))
	for builder, schema := range buildWithBothBuilders(t, field, nil, nil) {
		want := `{"examples":[{"cpu":{"color":"#ff0000"}},12345678901234567890]}`
		if got := marshalIacExtension(t, schema); got != want {
			t.Errorf("%s: %s = %s, want %s", builder, iacExtension, got, want)
		}
	}
}

func TestIacHints_NoExtensionWithoutKnobs(t *testing.T) {
	cases := map[string]*descriptor.Field{
		"no annotation":      makeFieldWithExtension("name", descriptorpb.FieldDescriptorProto_TYPE_STRING, nil),
		"annotation, no iac": makeFieldWithExtension("name", descriptorpb.FieldDescriptorProto_TYPE_STRING, &options.JSONSchema{Description: "A name."}),
		"empty iac":          makeFieldWithExtension("name", descriptorpb.FieldDescriptorProto_TYPE_STRING, withIac(&options.IacHints{})),
	}
	for name, field := range cases {
		for builder, schema := range buildWithBothBuilders(t, field, nil, nil) {
			if got := extension(schema, iacExtension); got != nil {
				t.Errorf("%s (%s): %s = %v, want none", name, builder, iacExtension, got)
			}
		}
	}
}

func TestIacHints_EmittedOnEveryFieldShape(t *testing.T) {
	hints := withIac(&options.IacHints{RequiredByApi: true})
	messageField, messageReg, messageNames := makeMessageRefFieldWithExtension(t, "config", "Config", hints)
	repeatedMessageField, repeatedReg, repeatedNames := makeRepeatedMessageRefFieldWithExtension(t, "rules", "Rule", hints)
	mapField, mapReg := makeMapFieldWithExtension(t, "tags", descriptorpb.FieldDescriptorProto_TYPE_STRING, hints)
	cases := map[string]struct {
		field         *descriptor.Field
		reg           *descriptor.Registry
		resolvedNames map[string]string
	}{
		"scalar":           {field: makeFieldWithExtension("name", descriptorpb.FieldDescriptorProto_TYPE_STRING, hints)},
		"repeated scalar":  {field: makeRepeatedFieldWithExtension("labels", descriptorpb.FieldDescriptorProto_TYPE_STRING, hints)},
		"enum ref":         {field: makeEnumRefFieldWithExtension("kind", factsEnumType, hints), resolvedNames: factsResolvedNames},
		"wrapper":          {field: makeWrapperField("folder_id", ".google.protobuf.StringValue", hints)},
		"message ref":      {field: messageField, reg: messageReg, resolvedNames: messageNames},
		"repeated message": {field: repeatedMessageField, reg: repeatedReg, resolvedNames: repeatedNames},
		"map":              {field: mapField, reg: mapReg},
	}
	for name, c := range cases {
		for builder, schema := range buildWithBothBuilders(t, c.field, c.reg, c.resolvedNames) {
			if got, want := marshalIacExtension(t, schema), `{"requiredByApi":true}`; got != want {
				t.Errorf("%s (%s): %s = %s, want %s", name, builder, iacExtension, got, want)
			}
		}
	}
}

func TestIacHints_GoesNextToRef(t *testing.T) {
	field := makeEnumRefFieldWithExtension("kind", factsEnumType, withIac(&options.IacHints{RequiredByApi: true}))
	for builder, schema := range buildWithBothBuilders(t, field, nil, factsResolvedNames) {
		if schema.Ref != "#/components/schemas/Kind" || schema.OpenAPIV3Schema == nil || len(schema.AllOf) != 0 {
			t.Fatalf("%s: got ref %q and %#v, want keys next to the $ref", builder, schema.Ref, schema.OpenAPIV3Schema)
		}
		if got := marshalIacExtension(t, schema); got != `{"requiredByApi":true}` {
			t.Fatalf("%s: %s = %s", builder, iacExtension, got)
		}
	}
}

func TestIacHints_ExplicitExtensionWins(t *testing.T) {
	field := makeFieldWithExtension("name", descriptorpb.FieldDescriptorProto_TYPE_STRING, &options.JSONSchema{
		Iac:        &options.IacHints{RequiredByApi: true},
		Extensions: nil,
	})
	schema := &OpenAPIV3SchemaRef{OpenAPIV3Schema: &OpenAPIV3Schema{
		OpenAPIV3Extensions: OpenAPIV3Extensions{iacExtension: "explicit"},
	}}
	got := applyProtoFieldFacts(schema, field, nil)
	if got.OpenAPIV3Extensions[iacExtension] != "explicit" {
		t.Errorf("%s = %v, want the value from openapiv3_field.extensions", iacExtension, got.OpenAPIV3Extensions[iacExtension])
	}
}

func TestValidateIacHints_AcceptsGoodKnobs(t *testing.T) {
	query := makeFieldWithExtension("query", descriptorpb.FieldDescriptorProto_TYPE_STRING, withIac(&options.IacHints{
		Examples:      []string{`"a"`, `"b"`},
		ConflictsWith: []string{"legacy_query"},
		Requires:      []*options.IacHints_Requires{{Field: "product_type", Equals: `"apm"`}, {Field: "product_type"}},
	}))
	legacy := makeFieldWithExtension("legacy_query", descriptorpb.FieldDescriptorProto_TYPE_STRING, nil)
	product := makeFieldWithExtension("product_type", descriptorpb.FieldDescriptorProto_TYPE_STRING, nil)
	arm := inOneof(makeFieldWithExtension("apm", descriptorpb.FieldDescriptorProto_TYPE_STRING, withIac(&options.IacHints{ArmFixed: true})))
	object := makeFieldWithExtension("colors", descriptorpb.FieldDescriptorProto_TYPE_STRING, withIac(&options.IacHints{
		Examples: []string{`{"cpu": {"color": "#ff0000"}}`, `[1, 2]`, `true`, `null`, `1.5`},
	}))
	if err := validateIacHints([]*descriptor.Message{iacMessage(query, legacy, product, arm, object)}); err != nil {
		t.Fatalf("validateIacHints() = %v, want nil", err)
	}
}

func TestValidateIacHints_RejectsBadKnobs(t *testing.T) {
	cases := map[string]struct {
		field *descriptor.Field
		want  []string
	}{
		"example is not JSON": {
			field: makeFieldWithExtension("query", descriptorpb.FieldDescriptorProto_TYPE_STRING, withIac(&options.IacHints{
				Examples: []string{`"fine"`, `source logs`},
			})),
			want: []string{"example.v1.Thing.query", "examples[1]", "not valid JSON", `"source logs"`},
		},
		"untestable next to another knob": {
			field: makeFieldWithExtension("query", descriptorpb.FieldDescriptorProto_TYPE_STRING, withIac(&options.IacHints{
				Untestable: "needs a real bucket",
				Examples:   []string{`"bucket"`},
			})),
			want: []string{"example.v1.Thing.query", "untestable is set next to another knob"},
		},
		"example is empty": {
			field: makeFieldWithExtension("query", descriptorpb.FieldDescriptorProto_TYPE_STRING, withIac(&options.IacHints{
				Examples: []string{""},
			})),
			want: []string{"examples[0]", "not valid JSON"},
		},
		"equals is not JSON": {
			field: makeFieldWithExtension("query", descriptorpb.FieldDescriptorProto_TYPE_STRING, withIac(&options.IacHints{
				Requires: []*options.IacHints_Requires{{Field: "other", Equals: "apm"}},
			})),
			want: []string{"example.v1.Thing.query", "requires[0].equals", "not valid JSON", `"apm"`},
		},
		"conflicts_with names a field that does not exist": {
			field: makeFieldWithExtension("query", descriptorpb.FieldDescriptorProto_TYPE_STRING, withIac(&options.IacHints{
				ConflictsWith: []string{"nope"},
			})),
			want: []string{"example.v1.Thing.query", "conflicts_with[0]", `"nope"`, "not a sibling field", "message example.v1.Thing", "other"},
		},
		"conflicts_with names the field itself": {
			field: makeFieldWithExtension("query", descriptorpb.FieldDescriptorProto_TYPE_STRING, withIac(&options.IacHints{
				ConflictsWith: []string{"query"},
			})),
			want: []string{"conflicts_with[0]", `"query" is the field itself`},
		},
		"conflicts_with uses a JSON name": {
			field: makeFieldWithExtension("query", descriptorpb.FieldDescriptorProto_TYPE_STRING, withIac(&options.IacHints{
				ConflictsWith: []string{"otherField"},
			})),
			want: []string{"conflicts_with[0]", `"otherField"`, "Use the proto field name"},
		},
		"requires names a field that does not exist": {
			field: makeFieldWithExtension("query", descriptorpb.FieldDescriptorProto_TYPE_STRING, withIac(&options.IacHints{
				Requires: []*options.IacHints_Requires{{Field: "nope"}},
			})),
			want: []string{"requires[0].field", `"nope"`, "not a sibling field"},
		},
		"requires has an empty field": {
			field: makeFieldWithExtension("query", descriptorpb.FieldDescriptorProto_TYPE_STRING, withIac(&options.IacHints{
				Requires: []*options.IacHints_Requires{{Equals: `"x"`}},
			})),
			want: []string{"requires[0].field", "empty"},
		},
		"arm_fixed on a plain field": {
			field: makeFieldWithExtension("query", descriptorpb.FieldDescriptorProto_TYPE_STRING, withIac(&options.IacHints{
				ArmFixed: true,
			})),
			want: []string{"example.v1.Thing.query", "arm_fixed", "not in a oneof"},
		},
		"equals_any next to equals": {
			field: makeFieldWithExtension("query", descriptorpb.FieldDescriptorProto_TYPE_STRING, withIac(&options.IacHints{
				Requires: []*options.IacHints_Requires{{Field: "other", Equals: `"a"`, EqualsAny: []string{`"a"`, `"b"`}}},
			})),
			want: []string{"example.v1.Thing.query", "requires[0].equals_any", "next to equals"},
		},
		"equals_any has one value": {
			field: makeFieldWithExtension("query", descriptorpb.FieldDescriptorProto_TYPE_STRING, withIac(&options.IacHints{
				Requires: []*options.IacHints_Requires{{Field: "other", EqualsAny: []string{`"a"`}}},
			})),
			want: []string{"requires[0].equals_any has one value", "Write it as equals"},
		},
		"equals_any value is not JSON": {
			field: makeFieldWithExtension("query", descriptorpb.FieldDescriptorProto_TYPE_STRING, withIac(&options.IacHints{
				Requires: []*options.IacHints_Requires{{Field: "other", EqualsAny: []string{`"a"`, `b`}}},
			})),
			want: []string{"requires[0].equals_any[1] is not valid JSON", `"b"`},
		},
		"equals_any repeats a value": {
			field: makeFieldWithExtension("query", descriptorpb.FieldDescriptorProto_TYPE_STRING, withIac(&options.IacHints{
				Requires: []*options.IacHints_Requires{{Field: "other", EqualsAny: []string{`"a"`, `"a"`}}},
			})),
			want: []string{"requires[0].equals_any[1] repeats", "List each value once"},
		},
		"arm_fixed on a proto3 optional field": {
			field: withProto3Optional(inOneof(makeFieldWithExtension("query", descriptorpb.FieldDescriptorProto_TYPE_STRING, withIac(&options.IacHints{
				ArmFixed: true,
			})))),
			want: []string{"arm_fixed", "not in a oneof"},
		},
	}
	for name, c := range cases {
		other := makeFieldWithExtension("other", descriptorpb.FieldDescriptorProto_TYPE_STRING, nil)
		err := validateIacHints([]*descriptor.Message{iacMessage(c.field, other)})
		if err == nil {
			t.Errorf("%s: validateIacHints() = nil, want an error", name)
			continue
		}
		for _, part := range c.want {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("%s: error %q does not contain %q", name, err, part)
			}
		}
	}
}

func TestApplyTemplateV3_FailsOnBadIacKnob(t *testing.T) {
	field := makeFieldWithExtension("query", descriptorpb.FieldDescriptorProto_TYPE_STRING, withIac(&options.IacHints{
		ConflictsWith: []string{"nope"},
	}))
	message := iacMessage(field)
	_, err := applyTemplateV3(param{File: &descriptor.File{
		FileDescriptorProto: message.File.FileDescriptorProto,
		Messages:            []*descriptor.Message{message},
	}, reg: descriptor.NewRegistry()})
	if err == nil || !strings.Contains(err.Error(), "conflicts_with[0]") {
		t.Fatalf("applyTemplateV3() error = %v, want the conflicts_with error", err)
	}
}

func TestIacHints_ValueRequiresIsEmittedInCamelCase(t *testing.T) {
	field := makeFieldWithExtension("type", descriptorpb.FieldDescriptorProto_TYPE_STRING, withIac(&options.IacHints{
		ValueRequires: []*options.IacHints_ValueRequires{
			{Value: "ZENDESK", Requires: []*options.IacHints_Requires{
				{Field: "connector_config", Equals: `{"fields":[{"fieldName":"url"}]}`},
				{Field: "parent_id"},
			}},
			{Value: "SLACK", Untestable: "needs a Slack workspace"},
			{Value: "EMAIL", NeedsNothing: true},
		},
	}))
	want := `{"valueRequires":[` +
		`{"requires":[{"equals":{"fields":[{"fieldName":"url"}]},"field":"connectorConfig"},{"field":"parentId"}],"value":"ZENDESK"},` +
		`{"untestable":"needs a Slack workspace","value":"SLACK"},` +
		`{"needsNothing":true,"value":"EMAIL"}]}`
	for builder, schema := range buildWithBothBuilders(t, field, nil, nil) {
		if got := marshalIacExtension(t, schema); got != want {
			t.Errorf("%s: %s = %s, want %s", builder, iacExtension, got, want)
		}
	}
}

// enumField returns an enum field that has the knob, in a message with a sibling field.
func enumField(entries ...*options.IacHints_ValueRequires) []*descriptor.Message {
	field := makeFieldWithExtension("type", descriptorpb.FieldDescriptorProto_TYPE_ENUM, withIac(&options.IacHints{
		ValueRequires: entries,
	}))
	field.TypeName = proto.String(".example.v1.Kind")
	other := makeFieldWithExtension("config", descriptorpb.FieldDescriptorProto_TYPE_STRING, nil)
	return []*descriptor.Message{iacMessage(field, other)}
}

func kindValues(*descriptor.Field) ([]string, error) {
	return []string{"KIND_UNSPECIFIED", "SLACK", "ZENDESK"}, nil
}

func TestValidateIacValueRequires_AcceptsGoodKnobs(t *testing.T) {
	messages := enumField(
		&options.IacHints_ValueRequires{Value: "ZENDESK", Requires: []*options.IacHints_Requires{
			{Field: "config", Equals: `{"fields":[]}`},
		}},
		&options.IacHints_ValueRequires{Value: "SLACK", NeedsNothing: true},
	)
	if err := validateIacValueRequires(messages, kindValues); err != nil {
		t.Fatalf("validateIacValueRequires() = %v, want nil", err)
	}
}

func TestValidateIacValueRequires_IgnoresAFieldWithoutTheKnob(t *testing.T) {
	plain := makeFieldWithExtension("name", descriptorpb.FieldDescriptorProto_TYPE_STRING, nil)
	lookup := func(*descriptor.Field) ([]string, error) { t.Fatal("lookup called"); return nil, nil }
	if err := validateIacValueRequires([]*descriptor.Message{iacMessage(plain)}, lookup); err != nil {
		t.Fatalf("validateIacValueRequires() = %v, want nil", err)
	}
}

func TestValidateIacValueRequires_RejectsBadKnobs(t *testing.T) {
	cases := map[string]struct {
		entries []*options.IacHints_ValueRequires
		want    []string
	}{
		"empty value": {
			entries: []*options.IacHints_ValueRequires{{Untestable: "x"}},
			want:    []string{"example.v1.Thing.type", "value_requires[0].value is empty"},
		},
		"value is not in the enum": {
			entries: []*options.IacHints_ValueRequires{{Value: "TEAMS", Untestable: "x"}},
			want:    []string{"value_requires[0].value", `"TEAMS"`, "not a value of the enum", "KIND_UNSPECIFIED, SLACK, ZENDESK"},
		},
		"value appears twice": {
			entries: []*options.IacHints_ValueRequires{
				{Value: "SLACK", Untestable: "x"}, {Value: "SLACK", Untestable: "y"},
			},
			want: []string{"value_requires[1].value", `"SLACK" appears twice`},
		},
		"requires and untestable together": {
			entries: []*options.IacHints_ValueRequires{{Value: "SLACK", Untestable: "x",
				Requires: []*options.IacHints_Requires{{Field: "config"}}}},
			want: []string{"value_requires[0]", "more than one of requires, untestable, and needs_nothing"},
		},
		"needs_nothing and untestable together": {
			entries: []*options.IacHints_ValueRequires{{Value: "SLACK", Untestable: "x", NeedsNothing: true}},
			want:    []string{"value_requires[0]", "more than one of requires, untestable, and needs_nothing"},
		},
		"no form": {
			entries: []*options.IacHints_ValueRequires{{Value: "SLACK"}},
			want:    []string{"value_requires[0]", "none of requires, untestable, and needs_nothing"},
		},
		"requires names a field that does not exist": {
			entries: []*options.IacHints_ValueRequires{{Value: "SLACK",
				Requires: []*options.IacHints_Requires{{Field: "nope"}}}},
			want: []string{"value_requires[0].requires[0].field", `"nope"`, "not a sibling field"},
		},
		"equals is not JSON": {
			entries: []*options.IacHints_ValueRequires{{Value: "SLACK",
				Requires: []*options.IacHints_Requires{{Field: "config", Equals: "url"}}}},
			want: []string{"value_requires[0].requires[0].equals", "not valid JSON", `"url"`},
		},
	}
	for name, c := range cases {
		err := validateIacValueRequires(enumField(c.entries...), kindValues)
		if err == nil {
			t.Errorf("%s: validateIacValueRequires() = nil, want an error", name)
			continue
		}
		for _, part := range c.want {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("%s: error %q does not contain %q", name, err, part)
			}
		}
	}
}

func TestValidateIacValueRequires_RejectsAFieldThatIsNotAnEnum(t *testing.T) {
	field := makeFieldWithExtension("type", descriptorpb.FieldDescriptorProto_TYPE_STRING, withIac(&options.IacHints{
		ValueRequires: []*options.IacHints_ValueRequires{{Value: "SLACK", Untestable: "x"}},
	}))
	err := validateIacValueRequires([]*descriptor.Message{iacMessage(field)}, kindValues)
	if err == nil || !strings.Contains(err.Error(), "not an enum") {
		t.Errorf("validateIacValueRequires() = %v, want an error that says the field is not an enum", err)
	}
}

func TestValidateIacValueRequires_ReportsAnEnumThatCannotBeFound(t *testing.T) {
	lookup := func(*descriptor.Field) ([]string, error) { return nil, errors.New("no enum found") }
	err := validateIacValueRequires(enumField(&options.IacHints_ValueRequires{Value: "SLACK", Untestable: "x"}), lookup)
	if err == nil || !strings.Contains(err.Error(), "no enum found") {
		t.Errorf("validateIacValueRequires() = %v, want the lookup error", err)
	}
}

func valueRequiresNames(t *testing.T, got map[string]interface{}) []string {
	t.Helper()
	list, _ := got["valueRequires"].([]map[string]interface{})
	names := make([]string, 0, len(list))
	for _, e := range list {
		names = append(names, e["value"].(string))
	}
	return names
}

func TestIacExtensionValue_LeavesOutValueRequiresOfAHiddenValue(t *testing.T) {
	field := enumField(
		&options.IacHints_ValueRequires{Value: "SLACK", Untestable: "needs a workspace"},
		&options.IacHints_ValueRequires{Value: "PUSH", Untestable: "hidden value"},
		&options.IacHints_ValueRequires{Value: "ZENDESK", Untestable: "needs an account"},
	)[0].Fields[0]
	shows := func(names ...string) enumValueLookup {
		return func(*descriptor.Field) ([]string, error) { return names, nil }
	}
	for name, tc := range map[string]struct {
		visible enumValueLookup
		want    []string
	}{
		"a hidden value is left out": {shows("KIND_UNSPECIFIED", "SLACK", "ZENDESK"), []string{"SLACK", "ZENDESK"}},
		"every value is shown":       {shows("SLACK", "PUSH", "ZENDESK"), []string{"SLACK", "PUSH", "ZENDESK"}},
		"no lookup keeps all":        {nil, []string{"SLACK", "PUSH", "ZENDESK"}},
		"a lookup error keeps all": {func(*descriptor.Field) ([]string, error) { return nil, errors.New("no enum") },
			[]string{"SLACK", "PUSH", "ZENDESK"}},
	} {
		if got := valueRequiresNames(t, iacExtensionValue(field, tc.visible)); !slices.Equal(got, tc.want) {
			t.Errorf("%s: entries = %v, want %v", name, got, tc.want)
		}
	}
	if got := iacExtensionValue(field, shows("KIND_UNSPECIFIED")); got != nil {
		t.Errorf("every entry hidden: extension = %v, want none", got)
	}
}

func TestRegistryVisibleEnumValues_HidesADevValue(t *testing.T) {
	devValue := &descriptorpb.EnumValueOptions{}
	proto.SetExtension(devValue, visibility.E_ValueVisibility, &visibility.VisibilityRule{Restriction: "DEV"})
	file := &descriptorpb.FileDescriptorProto{
		Name: proto.String("kind.proto"), Package: proto.String("example.v1"), Syntax: proto.String("proto3"),
		Options: &descriptorpb.FileOptions{GoPackage: proto.String("example.com/path/to/example;example")},
		EnumType: []*descriptorpb.EnumDescriptorProto{{
			Name: proto.String("Kind"),
			Value: []*descriptorpb.EnumValueDescriptorProto{
				{Name: proto.String("KIND_UNSPECIFIED"), Number: proto.Int32(0)},
				{Name: proto.String("SLACK"), Number: proto.Int32(1)},
				{Name: proto.String("PUSH"), Number: proto.Int32(2), Options: devValue},
			},
		}},
	}
	field := makeFieldWithExtension("type", descriptorpb.FieldDescriptorProto_TYPE_ENUM, nil)
	field.TypeName = proto.String(".example.v1.Kind")
	for name, tc := range map[string]struct {
		selectors []string
		want      []string
	}{
		"published view hides DEV": {[]string{"PREVIEW"}, []string{"KIND_UNSPECIFIED", "SLACK"}},
		"full view shows DEV":      {[]string{"PREVIEW", "DEV"}, []string{"KIND_UNSPECIFIED", "SLACK", "PUSH"}},
	} {
		reg := descriptor.NewRegistry()
		reg.SetVisibilityRestrictionSelectors(tc.selectors)
		if err := reg.Load(&pluginpb.CodeGeneratorRequest{ProtoFile: []*descriptorpb.FileDescriptorProto{file}}); err != nil {
			t.Fatalf("reg.Load: %v", err)
		}
		got, err := registryVisibleEnumValues(reg)(field)
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("%s: values = %v, %v, want %v", name, got, err, tc.want)
		}
	}
}

func TestIacHints_EqualsAnyIsEmittedInCamelCase(t *testing.T) {
	field := makeFieldWithExtension("time_zone", descriptorpb.FieldDescriptorProto_TYPE_STRING, withIac(&options.IacHints{
		Requires: []*options.IacHints_Requires{{Field: "format_standard", EqualsAny: []string{`"JAVASDF"`, `"GOLANG"`}}},
	}))
	want := `{"requires":[{"equalsAny":["JAVASDF","GOLANG"],"field":"formatStandard"}]}`
	for builder, schema := range buildWithBothBuilders(t, field, nil, nil) {
		if got := marshalIacExtension(t, schema); got != want {
			t.Errorf("%s: %s = %s, want %s", builder, iacExtension, got, want)
		}
	}
}

// A hidden value of an enum sibling is left out of equalsAny, because the reader of the spec does not
// see it. One value that is left is equals, and with none left the entry keeps only the sibling.
func TestIacExtensionValue_LeavesOutAHiddenEqualsAnyValue(t *testing.T) {
	zone := makeFieldWithExtension("time_zone", descriptorpb.FieldDescriptorProto_TYPE_STRING, withIac(&options.IacHints{
		Requires: []*options.IacHints_Requires{{Field: "standard", EqualsAny: []string{`"JAVASDF"`, `"GOLANG"`, `"PICOTS"`}}},
	}))
	standard := makeFieldWithExtension("standard", descriptorpb.FieldDescriptorProto_TYPE_ENUM, nil)
	iacMessage(zone, standard)
	shows := func(names ...string) enumValueLookup {
		return func(f *descriptor.Field) ([]string, error) {
			if f != standard {
				t.Fatalf("looked up the enum of %s, want standard", f.GetName())
			}
			return names, nil
		}
	}
	for name, tc := range map[string]struct {
		visible enumValueLookup
		want    string
	}{
		"every value is shown":             {shows("JAVASDF", "GOLANG", "PICOTS"), `[{"equalsAny":["JAVASDF","GOLANG","PICOTS"],"field":"standard"}]`},
		"a hidden value is left out":       {shows("JAVASDF", "GOLANG"), `[{"equalsAny":["JAVASDF","GOLANG"],"field":"standard"}]`},
		"one shown value is equals":        {shows("GOLANG"), `[{"equals":"GOLANG","field":"standard"}]`},
		"no shown value keeps the sibling": {shows("SECONDSTS"), `[{"field":"standard"}]`},
		"no lookup keeps all":              {nil, `[{"equalsAny":["JAVASDF","GOLANG","PICOTS"],"field":"standard"}]`},
		"a lookup error keeps all": {func(*descriptor.Field) ([]string, error) { return nil, errors.New("no enum") },
			`[{"equalsAny":["JAVASDF","GOLANG","PICOTS"],"field":"standard"}]`},
	} {
		b, err := json.Marshal(iacExtensionValue(zone, tc.visible)["requires"])
		if err != nil {
			t.Fatal(err)
		}
		if got := string(b); got != tc.want {
			t.Errorf("%s: requires = %s, want %s", name, got, tc.want)
		}
	}
}

// A sibling that is not an enum has no hidden values: every value stays.
func TestIacExtensionValue_KeepsEqualsAnyOfASiblingThatIsNotAnEnum(t *testing.T) {
	zone := makeFieldWithExtension("time_zone", descriptorpb.FieldDescriptorProto_TYPE_STRING, withIac(&options.IacHints{
		Requires: []*options.IacHints_Requires{{Field: "region", EqualsAny: []string{`"eu"`, `"us"`}}},
	}))
	iacMessage(zone, makeFieldWithExtension("region", descriptorpb.FieldDescriptorProto_TYPE_STRING, nil))
	hidesAll := func(*descriptor.Field) ([]string, error) { return nil, nil }
	b, err := json.Marshal(iacExtensionValue(zone, hidesAll)["requires"])
	if err != nil {
		t.Fatal(err)
	}
	if want := `[{"equalsAny":["eu","us"],"field":"region"}]`; string(b) != want {
		t.Errorf("requires = %s, want %s", b, want)
	}
}
