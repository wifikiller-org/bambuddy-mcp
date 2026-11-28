package main

import "testing"

func TestPresetDependenciesSeparatesDeclaredEvidence(t *testing.T) {
	originals := []originalPreset{
		{Name: "Child", JSON: []byte(`{"inherits":"Parent","compatible_printers":["Bambu Lab A1 0.2 nozzle"]}`)},
		{Name: "Parent", JSON: []byte(`{"inherits":"Bundled profile"}`)},
	}
	groups := map[string]any{"filament": []any{map[string]any{"name": "Parent"}}}
	got, err := presetDependencies(originals, groups)
	if err != nil || got[0]["parent_evidence"] != "archive_and_local_candidates" || got[1]["parent_evidence"] != "unverified_base" {
		t.Fatalf("%v %v", got, err)
	}
}
