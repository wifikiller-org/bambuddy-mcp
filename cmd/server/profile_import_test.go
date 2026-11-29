package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

const samplePreset = `{"name":"Test PETG","type":"filament","flow":["0.95"],"sequence":9007199254740993}`

func zipPreset(t *testing.T, path, data string) []byte {
	t.Helper()
	return zipPresets(t, map[string]string{path: data})
}

func zipPresets(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for path, data := range entries {
		w, err := z.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestPresetFilamentEvidence(t *testing.T) {
	for _, tc := range []struct {
		name string
		data string
		path string
		ok   bool
	}{
		{"id only", `{"name":"Test PETG","filament_settings_id":["Test PETG"]}`, "", true},
		{"path only", `{"name":"Test PETG","flow":["0.95"]}`, "bundle/filament/test.json", true},
		{"no evidence", `{"name":"Test PETG"}`, "", false},
		{"explicit printer", `{"name":"Test PETG","type":"printer","filament_settings_id":["Test PETG"]}`, "filament/test.json", false},
		{"conflicting ids", `{"name":"Test PETG","filament_settings_id":["Test PETG"],"print_settings_id":"Process"}`, "", false},
		{"printer id", `{"name":"Test PETG","type":"filament","printer_settings_id":"Printer"}`, "", false},
		{"conflicting path", samplePreset, "printer/test.json", false},
		{"conflicting directories", `{"name":"Test PETG"}`, "filament/process/test.json", false},
		{"id versus path", `{"name":"Test PETG","filament_settings_id":["Test PETG"]}`, "machine/test.json", false},
		{"invalid type", `{"name":"Test PETG","type":null,"filament_settings_id":["Test PETG"]}`, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := PresetArchive{"test.json", []byte(tc.data)}
			if tc.path != "" {
				in = PresetArchive{"test.zip", zipPreset(t, tc.path, tc.data)}
			}
			got, err := parsePresetArchive(in)
			if (err == nil) != tc.ok {
				t.Fatalf("expected valid=%v, got %v", tc.ok, err)
			}
			if tc.ok && (len(got) != 1 || string(got[0].JSON) != tc.data) {
				t.Fatalf("original bytes changed: %v", got)
			}
		})
	}
}

func TestBundleMetadataAndInferredPresetValidationAndReadback(t *testing.T) {
	original := `{"name":"Test PETG","values":[1e-7,{"decimal":1.00}],"sequence":9007199254740993}`
	stored := strings.ReplaceAll(strings.ReplaceAll(original, "1e-7", "1e-07"), "1.00", "1.0")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/local-presets/":
			fmt.Fprint(w, `{"filament":[],"printer":[],"process":[]}`)
		case "/api/v1/local-presets/42":
			fmt.Fprintf(w, `{"name":"Test PETG","preset_type":"filament","setting":%s}`, stored)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	c := bambuddy.New(server.URL, "test")
	in := PresetArchive{"test.zip", zipPresets(t, map[string]string{
		"bundle_structure.json": `{"filament":["filament/test.json"]}`,
		"filament/test.json":    original,
	})}
	got, err := validatePresetArchive(context.Background(), c, in)
	if err != nil || got.(map[string]any)["valid"] != true {
		t.Fatalf("validation: %v %v", got, err)
	}
	got, err = verifyPresetImport(context.Background(), c, PresetReadback{42, in})
	if err != nil || got.(map[string]any)["original_parameters_match"] != true {
		t.Fatalf("readback: %v %v", got, err)
	}
}

func TestBundleMetadataSafety(t *testing.T) {
	for _, tc := range []struct {
		name    string
		entries map[string]string
	}{
		{"manifest only", map[string]string{"bundle_structure.json": `{}`}},
		{"unsafe manifest", map[string]string{"../bundle_structure.json": `{}`, "test.json": samplePreset}},
		{"oversized manifest", map[string]string{"bundle_structure.json": strings.Repeat(" ", maxPresetFile+1), "test.json": samplePreset}},
		{"invalid manifest", map[string]string{"bundle_structure.json": `{`, "test.json": samplePreset}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parsePresetArchive(PresetArchive{"test.zip", zipPresets(t, tc.entries)}); err == nil {
				t.Fatal("expected archive rejection")
			}
		})
	}
}

func TestSameJSONValueExactNumbers(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		same bool
	}{
		{`1e-7`, `1e-07`, true},
		{`1.00`, `1.0`, true},
		{`1000`, `1e3`, true},
		{`-0.0`, `0e99999999999999999999`, true},
		{`1e99999999999999999999`, `10e99999999999999999998`, true},
		{`[1e-7,{"value":1.00}]`, `[1e-07,{"value":1.0}]`, true},
		{`9007199254740993`, `9007199254740992`, false},
		{`[9007199254740993]`, `[9007199254740992]`, false},
		{`1e-7`, `1e-8`, false},
		{`-1`, `1`, false},
		{`"1.00"`, `"1.0"`, false},
		{`1`, `"1"`, false},
		{`{"a":null}`, `{"b":null}`, false},
		{`[1]`, `[1,2]`, false},
	} {
		t.Run(tc.a+" vs "+tc.b, func(t *testing.T) {
			if got := sameJSONValue(json.RawMessage(tc.a), json.RawMessage(tc.b)); got != tc.same {
				t.Fatalf("expected equal=%v, got %v", tc.same, got)
			}
		})
	}
}

func TestParsePresetArchive(t *testing.T) {
	cases := []struct {
		name string
		data []byte
		ok   bool
	}{
		{"good.json", []byte(samplePreset), true},
		{"good.zip", zipPreset(t, "filament/original.json", samplePreset), true},
		{"bad.zip", []byte("broken"), false},
		{"bad.zip", zipPreset(t, "../original.json", samplePreset), false},
		{"bad.zip", zipPreset(t, "large.json", strings.Repeat(" ", maxPresetFile+1)), false},
		{"bad.json", []byte(strings.Replace(samplePreset, "filament", "printer", 1)), false},
		{"bad.json", []byte(`{"name":"Test","type":"filament","type":"process"}`), false},
	}
	for i, c := range cases {
		got, err := parsePresetArchive(PresetArchive{c.name, c.data})
		if (err == nil) != c.ok {
			t.Fatalf("case %d: %v", i, err)
		}
		if c.ok && string(got[0].JSON) != samplePreset {
			t.Fatalf("case %d changed original bytes", i)
		}
	}
}

func TestReadbackPreservesIntegerPrecisionAndDetectsDifferences(t *testing.T) {
	setting := samplePreset
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/api/v1/local-presets/42" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		fmt.Fprintf(w, `{"name":"Test PETG","preset_type":"filament","setting":%s}`, setting)
	}))
	defer server.Close()
	c := bambuddy.New(server.URL, "test")
	in := PresetReadback{42, PresetArchive{"test.json", []byte(samplePreset)}}
	for _, match := range []bool{true, false} {
		if !match {
			setting = strings.Replace(setting, "9007199254740993", "9007199254740992", 1)
		}
		got, err := verifyPresetImport(context.Background(), c, in)
		if err != nil || got.(map[string]any)["original_parameters_match"] != match {
			t.Fatalf("match %v: %v %v", match, got, err)
		}
	}
}

func TestTruncatedPresetZIPReportsReceivedFingerprint(t *testing.T) {
	original := zipPreset(t, "filament/test.json", samplePreset)
	received := original[:len(original)-22]
	_, err := parsePresetArchive(PresetArchive{Filename: "test.zip", Data: received})
	if err == nil || !strings.Contains(err.Error(), digest(received)) || strings.Contains(err.Error(), digest(original)) {
		t.Fatalf("expected received ZIP fingerprint, got %v", err)
	}
	if _, err := parsePresetArchive(PresetArchive{Filename: "test.zip", Data: original}); err != nil {
		t.Fatalf("original ZIP must still parse: %v", err)
	}
}
