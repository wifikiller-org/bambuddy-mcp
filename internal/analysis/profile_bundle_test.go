package analysis

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestResolveProfileBundleInheritanceAndCompanions(t *testing.T) {
	bundle := ProfileBundle{
		SlicerVersion: "02.08.02.61",
		Category:      "machine",
		Profiles: map[string]json.RawMessage{
			"base":   json.RawMessage(`{"name":"base","type":"machine","unknown_setting":["base"],"machine_start_gcode":"generic","printable_height":"200"}`),
			"model":  json.RawMessage(`{"name":"model","inherits":"base","printable_height":"256"}`),
			"nozzle": json.RawMessage(`{"name":"nozzle","inherits":"model","printer_variant":"0.4","nozzle_diameter":["0.4"],"unknown_setting":["child"]}`),
		},
		Companions: map[string][]json.RawMessage{
			"model": {json.RawMessage(`{"name":"model template machine_start_gcode","type":"machine","machine_start_gcode":"model-specific"}`)},
		},
	}
	resolved, err := ResolveProfileBundle(bundle, "02.08.02.61", "nozzle")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(resolved.Chain, []string{"base", "model", "nozzle"}) {
		t.Fatalf("unexpected chain: %v", resolved.Chain)
	}
	for key, want := range map[string]string{
		"unknown_setting": `["child"]`, "nozzle_diameter": `["0.4"]`,
		"machine_start_gcode": `"model-specific"`, "printable_height": `"256"`,
		"name": `"nozzle"`, "printer_variant": `"0.4"`,
	} {
		if got := string(resolved.Values[key]); got != want {
			t.Errorf("%s = %s; want %s", key, got, want)
		}
	}
	if _, ok := resolved.Values["inherits"]; ok {
		t.Fatal("flattened profile still contains inherits")
	}
}

func TestResolveProfileBundleRejectsUnreliableInput(t *testing.T) {
	tests := []struct {
		name      string
		profiles  map[string]json.RawMessage
		templates map[string][]json.RawMessage
		version   string
		expected  string
	}{
		{"missing parent", map[string]json.RawMessage{"a": json.RawMessage(`{"inherits":"missing"}`)}, nil, "v1", "missing machine profile"},
		{"cycle", map[string]json.RawMessage{"a": json.RawMessage(`{"inherits":"b"}`), "b": json.RawMessage(`{"inherits":"a"}`)}, nil, "v1", "cycle"},
		{"version", map[string]json.RawMessage{"a": json.RawMessage(`{}`)}, nil, "v2", "does not match"},
		{"duplicate key", map[string]json.RawMessage{"a": json.RawMessage(`{"name":"a","name":"b"}`)}, nil, "v1", "duplicate"},
		{"null parent", map[string]json.RawMessage{"a": json.RawMessage(`{"inherits":null}`)}, nil, "v1", "invalid parent"},
		{"wrong identity", map[string]json.RawMessage{"a": json.RawMessage(`{"name":"b"}`)}, nil, "v1", "identity"},
		{"wrong category", map[string]json.RawMessage{"a": json.RawMessage(`{"type":"filament"}`)}, nil, "v1", "category"},
		{"wrong companion category", map[string]json.RawMessage{"a": json.RawMessage(`{}`)}, map[string][]json.RawMessage{"a": {json.RawMessage(`{"type":"filament","gcode":"wrong"}`)}}, "v1", "companion has incompatible category"},
		{"null companion category", map[string]json.RawMessage{"a": json.RawMessage(`{}`)}, map[string][]json.RawMessage{"a": {json.RawMessage(`{"type":null}`)}}, "v1", "companion has incompatible category"},
		{"invalid trailing", map[string]json.RawMessage{"a": json.RawMessage(`{} garbage`)}, nil, "v1", "trailing"},
		{"ambiguous templates", map[string]json.RawMessage{"a": json.RawMessage(`{}`)}, map[string][]json.RawMessage{"a": {json.RawMessage(`{"gcode":"one"}`), json.RawMessage(`{"gcode":"two"}`)}}, "v1", "ambiguous"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ResolveProfileBundle(ProfileBundle{SlicerVersion: "v1", Category: "machine", Profiles: tt.profiles, Companions: tt.templates}, tt.version, "a")
			if err == nil || !strings.Contains(err.Error(), tt.expected) {
				t.Fatalf("expected %q error, got %v", tt.expected, err)
			}
		})
	}
}

func TestResolveProfileBundleDoesNotInheritParentName(t *testing.T) {
	bundle := ProfileBundle{
		SlicerVersion: "v1", Category: "machine",
		Profiles: map[string]json.RawMessage{
			"base":  json.RawMessage(`{"name":"base","other":"inherited"}`),
			"child": json.RawMessage(`{"inherits":"base"}`),
		},
		Companions: map[string][]json.RawMessage{
			"child": {json.RawMessage(`{"gcode":"template without type"}`)},
		},
	}
	resolved, err := ResolveProfileBundle(bundle, "v1", "child")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := resolved.Values["name"]; ok {
		t.Fatalf("parent name leaked into child: %s", resolved.Values["name"])
	}
	if string(resolved.Values["other"]) != `"inherited"` || string(resolved.Values["gcode"]) != `"template without type"` {
		t.Fatalf("expected inherited and companion settings: %v", resolved.Values)
	}
}
