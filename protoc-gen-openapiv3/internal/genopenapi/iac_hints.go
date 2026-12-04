package genopenapi

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/grpc-ecosystem/grpc-gateway/v2/internal/casing"
	"github.com/grpc-ecosystem/grpc-gateway/v2/internal/descriptor"
	options "github.com/grpc-ecosystem/grpc-gateway/v2/protoc-gen-openapiv3/options"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
)

// iacExtension holds the openapiv3_field.iac knobs of a field. The Terraform
// test generator reads it. It changes only the generated tests.
const iacExtension = "x-coralogix-iac"

// fieldIacHints returns the field's openapiv3_field.iac message, or nil.
func fieldIacHints(field *descriptor.Field) *options.IacHints {
	if field.Options == nil || !proto.HasExtension(field.Options, options.E_Openapiv3Field) {
		return nil
	}
	fieldExtension, ok := proto.GetExtension(field.Options, options.E_Openapiv3Field).(*options.JSONSchema)
	if !ok {
		return nil
	}
	return fieldExtension.GetIac()
}

// iacExtensionValue returns the value of the x-coralogix-iac extension for a
// field, or nil when the field has no knob set. Keys are camelCase. Sibling
// field names are JSON names, the same names as the schema properties.
// Examples, `equals`, and `equalsAny` are copied as JSON. validateIacHints checks them.
//
// visibleValues, when set, names the values of the enum of the field that the
// spec shows. A value_requires entry for a hidden value (for example a DEV
// value) is left out, because a reader of the spec checks each entry against
// the enum that it sees. validateIacValueRequires has already checked the
// entry against every value of the enum.
func iacExtensionValue(field *descriptor.Field, visibleValues enumValueLookup) map[string]interface{} {
	hints := fieldIacHints(field)
	if hints == nil {
		return nil
	}
	value := map[string]interface{}{}
	if examples := hints.GetExamples(); len(examples) > 0 {
		raw := make([]RawExample, 0, len(examples))
		for _, example := range examples {
			raw = append(raw, RawExample(example))
		}
		value["examples"] = raw
	}
	if hints.GetRequiredByApi() {
		value["requiredByApi"] = true
	}
	if names := hints.GetConflictsWith(); len(names) > 0 {
		jsonNames := make([]string, 0, len(names))
		for _, name := range names {
			jsonNames = append(jsonNames, casing.JSONCamelCase(name))
		}
		value["conflictsWith"] = jsonNames
	}
	if requires := hints.GetRequires(); len(requires) > 0 {
		value["requires"] = requiresValue(field, requires, visibleValues)
	}
	if entries := shownValueRequires(field, hints.GetValueRequires(), visibleValues); len(entries) > 0 {
		list := make([]map[string]interface{}, 0, len(entries))
		for _, e := range entries {
			entry := map[string]interface{}{"value": e.GetValue()}
			if requires := e.GetRequires(); len(requires) > 0 {
				entry["requires"] = requiresValue(field, requires, visibleValues)
			}
			if e.GetUntestable() != "" {
				entry["untestable"] = e.GetUntestable()
			}
			if e.GetNeedsNothing() {
				entry["needsNothing"] = true
			}
			list = append(list, entry)
		}
		value["valueRequires"] = list
	}
	if hints.GetArmFixed() {
		value["armFixed"] = true
	}
	if reason := hints.GetUntestable(); reason != "" {
		value["untestable"] = reason
	}
	if len(value) == 0 {
		return nil
	}
	return value
}

// shownValueRequires returns the entries for the values that the spec shows. It returns all entries
// when it cannot tell which values the spec shows: a validation error is not its job.
func shownValueRequires(field *descriptor.Field, entries []*options.IacHints_ValueRequires, visibleValues enumValueLookup) []*options.IacHints_ValueRequires {
	if len(entries) == 0 || visibleValues == nil {
		return entries
	}
	visible, err := visibleValues(field)
	if err != nil {
		return entries
	}
	shown := make([]*options.IacHints_ValueRequires, 0, len(entries))
	for _, e := range entries {
		if slices.Contains(visible, e.GetValue()) {
			shown = append(shown, e)
		}
	}
	return shown
}

// requiresValue writes requires entries: the JSON name of the sibling and, when set, the value that it
// must have (`equals`) or the values that it may have (`equalsAny`).
//
// visibleValues, when set, names the values of an enum sibling that the spec shows. A hidden value is
// left out of `equalsAny`, because a reader of the spec checks each value against the enum that it
// sees. One value that is left is written as `equals`. When every value is hidden, the entry keeps
// only the sibling: the spec shows no value that the field accepts.
func requiresValue(field *descriptor.Field, requires []*options.IacHints_Requires, visibleValues enumValueLookup) []map[string]interface{} {
	entries := make([]map[string]interface{}, 0, len(requires))
	for _, r := range requires {
		entry := map[string]interface{}{"field": casing.JSONCamelCase(r.GetField())}
		if r.GetEquals() != "" {
			entry["equals"] = RawExample(r.GetEquals())
		}
		switch shown := shownEqualsAny(field, r, visibleValues); len(shown) {
		case 0:
		case 1:
			entry["equals"] = RawExample(shown[0])
		default:
			raw := make([]RawExample, 0, len(shown))
			for _, value := range shown {
				raw = append(raw, RawExample(value))
			}
			entry["equalsAny"] = raw
		}
		entries = append(entries, entry)
	}
	return entries
}

// shownEqualsAny returns the equals_any values that the spec shows. A value is hidden only when the
// sibling is an enum and the visibility selection hides the value. It returns every value when it
// cannot tell: a validation error is not its job.
func shownEqualsAny(field *descriptor.Field, r *options.IacHints_Requires, visibleValues enumValueLookup) []string {
	values := r.GetEqualsAny()
	if len(values) == 0 || visibleValues == nil || field.Message == nil {
		return values
	}
	i := slices.IndexFunc(field.Message.Fields, func(f *descriptor.Field) bool { return f.GetName() == r.GetField() })
	if i < 0 || field.Message.Fields[i].GetType() != descriptorpb.FieldDescriptorProto_TYPE_ENUM {
		return values
	}
	visible, err := visibleValues(field.Message.Fields[i])
	if err != nil {
		return values
	}
	shown := make([]string, 0, len(values))
	for _, value := range values {
		var name string
		if json.Unmarshal([]byte(value), &name) != nil || slices.Contains(visible, name) {
			shown = append(shown, value)
		}
	}
	return shown
}

// validateIacHints fails when an iac knob in the messages is wrong. The
// generator does not guess: a wrong knob would change the generated tests in
// a way the author did not mean.
func validateIacHints(messages []*descriptor.Message) error {
	for _, message := range messages {
		for _, field := range message.Fields {
			if err := validateFieldIacHints(field); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateFieldIacHints(field *descriptor.Field) error {
	hints := fieldIacHints(field)
	if hints == nil {
		return nil
	}
	where := fmt.Sprintf("openapiv3_field.iac on field %s", strings.TrimPrefix(field.FQFN(), "."))

	for i, example := range hints.GetExamples() {
		if !json.Valid([]byte(example)) {
			return fmt.Errorf("%s: examples[%d] is not valid JSON: %q. Write the value as the API sends it, for example '\"text\"' for a string", where, i, example)
		}
	}
	for i, name := range hints.GetConflictsWith() {
		if err := checkSiblingField(field, name); err != nil {
			return fmt.Errorf("%s: conflicts_with[%d]: %w", where, i, err)
		}
	}
	if err := checkRequires(field, where, "requires", hints.GetRequires()); err != nil {
		return err
	}
	if hints.GetArmFixed() && !isOneofArm(field) {
		return fmt.Errorf("%s: arm_fixed is set, but the field is not in a oneof. Use arm_fixed only on a field of a oneof", where)
	}
	if hints.GetUntestable() != "" && hasOtherKnob(hints) {
		return fmt.Errorf("%s: untestable is set next to another knob. No test sets the field, so keep only untestable", where)
	}
	return nil
}

// hasOtherKnob reports whether a knob other than untestable is set.
func hasOtherKnob(hints *options.IacHints) bool {
	return len(hints.GetExamples()) > 0 || hints.GetRequiredByApi() || len(hints.GetConflictsWith()) > 0 ||
		len(hints.GetRequires()) > 0 || hints.GetArmFixed() || len(hints.GetValueRequires()) > 0
}

// checkRequires checks the requires entries of a knob: each names a sibling field, and `equals`, when
// set, is JSON. `equals_any` lists two or more different JSON values, and is not set with `equals`.
// key says where the list is, for the error text.
func checkRequires(field *descriptor.Field, where, key string, requires []*options.IacHints_Requires) error {
	for i, r := range requires {
		if err := checkSiblingField(field, r.GetField()); err != nil {
			return fmt.Errorf("%s: %s[%d].field: %w", where, key, i, err)
		}
		if equals := r.GetEquals(); equals != "" && !json.Valid([]byte(equals)) {
			return fmt.Errorf("%s: %s[%d].equals is not valid JSON: %q. Write the value as the API sends it, for example '\"apm\"' for a string", where, key, i, equals)
		}
		if err := checkEqualsAny(r); err != nil {
			return fmt.Errorf("%s: %s[%d].%w", where, key, i, err)
		}
	}
	return nil
}

func checkEqualsAny(r *options.IacHints_Requires) error {
	values := r.GetEqualsAny()
	switch {
	case len(values) == 0:
		return nil
	case r.GetEquals() != "":
		return fmt.Errorf("equals_any is set next to equals. Keep equals for one value, or equals_any for two or more")
	case len(values) == 1:
		return fmt.Errorf("equals_any has one value. Write it as equals, or list every value that the API accepts")
	}
	for j, value := range values {
		if !json.Valid([]byte(value)) {
			return fmt.Errorf("equals_any[%d] is not valid JSON: %q. Write the value as the API sends it, for example '\"apm\"' for a string", j, value)
		}
		if slices.Contains(values[:j], value) {
			return fmt.Errorf("equals_any[%d] repeats %s. List each value once", j, value)
		}
	}
	return nil
}

// enumValueLookup returns the names of the values of the enum that an enum field has.
type enumValueLookup func(*descriptor.Field) ([]string, error)

// registryVisibleEnumValues is registryEnumValues for the values that the visibility selection
// of the registry shows.
func registryVisibleEnumValues(reg *descriptor.Registry) enumValueLookup {
	return func(field *descriptor.Field) ([]string, error) {
		if reg == nil {
			return nil, fmt.Errorf("no registry to look up enum %s", field.GetTypeName())
		}
		enum, err := reg.LookupEnum("", field.GetTypeName())
		if err != nil {
			return nil, err
		}
		names := make([]string, 0, len(enum.GetValue()))
		for _, v := range enum.GetValue() {
			if isVisible(getEnumValueVisibilityOption(v), reg) {
				names = append(names, v.GetName())
			}
		}
		return names, nil
	}
}

// registryEnumValues looks the enum of a field up in the registry.
func registryEnumValues(reg *descriptor.Registry) enumValueLookup {
	return func(field *descriptor.Field) ([]string, error) {
		if reg == nil {
			return nil, fmt.Errorf("no registry to look up enum %s", field.GetTypeName())
		}
		enum, err := reg.LookupEnum("", field.GetTypeName())
		if err != nil {
			return nil, err
		}
		names := make([]string, 0, len(enum.GetValue()))
		for _, v := range enum.GetValue() {
			names = append(names, v.GetName())
		}
		return names, nil
	}
}

// validateIacValueRequires fails when a value_requires knob in the messages is wrong. It needs the
// values of the enum of the field, so it is apart from validateIacHints.
func validateIacValueRequires(messages []*descriptor.Message, enumValues enumValueLookup) error {
	for _, message := range messages {
		for _, field := range message.Fields {
			if err := validateFieldValueRequires(field, enumValues); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateFieldValueRequires(field *descriptor.Field, enumValues enumValueLookup) error {
	hints := fieldIacHints(field)
	entries := hints.GetValueRequires()
	if len(entries) == 0 {
		return nil
	}
	where := fmt.Sprintf("openapiv3_field.iac on field %s", strings.TrimPrefix(field.FQFN(), "."))
	if field.GetType() != descriptorpb.FieldDescriptorProto_TYPE_ENUM {
		return fmt.Errorf("%s: value_requires is set, but the field is not an enum. Use value_requires only on an enum field", where)
	}
	values, err := enumValues(field)
	if err != nil {
		return fmt.Errorf("%s: value_requires: %w", where, err)
	}
	seen := map[string]bool{}
	for i, entry := range entries {
		key := fmt.Sprintf("value_requires[%d]", i)
		name := entry.GetValue()
		switch {
		case name == "":
			return fmt.Errorf("%s: %s.value is empty. Name a value of the enum", where, key)
		case !slices.Contains(values, name):
			return fmt.Errorf("%s: %s.value %q is not a value of the enum. Use the proto name of a value. The values are: %s",
				where, key, name, strings.Join(values, ", "))
		case seen[name]:
			return fmt.Errorf("%s: %s.value %q appears twice. Give each value one entry", where, key, name)
		}
		seen[name] = true
		set := 0
		for _, form := range []bool{len(entry.GetRequires()) > 0, entry.GetUntestable() != "", entry.GetNeedsNothing()} {
			if form {
				set++
			}
		}
		switch {
		case set > 1:
			return fmt.Errorf("%s: %s sets more than one of requires, untestable, and needs_nothing. Set one of them", where, key)
		case set == 0:
			return fmt.Errorf("%s: %s sets none of requires, untestable, and needs_nothing. Set requires, untestable with the reason, or needs_nothing", where, key)
		}
		if err := checkRequires(field, where, key+".requires", entry.GetRequires()); err != nil {
			return err
		}
	}
	return nil
}

// checkSiblingField checks that name is another field of the same message.
func checkSiblingField(field *descriptor.Field, name string) error {
	if name == "" {
		return fmt.Errorf("the field name is empty")
	}
	if name == field.GetName() {
		return fmt.Errorf("%q is the field itself. Name a sibling field", name)
	}
	siblings := make([]string, 0, len(field.Message.Fields))
	for _, sibling := range field.Message.Fields {
		if sibling.GetName() == name {
			return nil
		}
		if sibling != field {
			siblings = append(siblings, sibling.GetName())
		}
	}
	slices.Sort(siblings)
	return fmt.Errorf("%q is not a sibling field of message %s. Use the proto field name. The sibling fields are: %s",
		name, strings.TrimPrefix(field.Message.FQMN(), "."), strings.Join(siblings, ", "))
}

// isOneofArm reports whether the field is in a real oneof. A proto3 optional
// field sits in a synthetic oneof, which does not count.
func isOneofArm(field *descriptor.Field) bool {
	return field.OneofIndex != nil && !field.GetProto3Optional()
}
