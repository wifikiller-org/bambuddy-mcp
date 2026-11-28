package main

import (
	"archive/zip"
	"bytes"
	"context"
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
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	w, err := z.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.Write([]byte(data)); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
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
