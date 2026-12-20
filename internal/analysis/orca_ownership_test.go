package analysis

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestOrcaOwnershipIntegrityAndProvenance(t *testing.T) {
	schema, err := LoadOrcaOwnership(orca254Ownership)
	if err != nil {
		t.Fatal(err)
	}
	if schema.SlicerVersion != "2.5.4" || schema.SchemaSHA256 != Orca254OwnershipSHA256 ||
		!strings.Contains(schema.Provenance, "74449c731fb5ebcbb13dd950aa2016feef83a76c") ||
		schema.Keys["printer_model"] != "machine" || schema.Keys["filament_flow_ratio"] != "filament" ||
		schema.Keys["ironing_expansion"] != "" || schema.Keys["inherits"] != "" {
		t.Fatalf("unexpected schema: %+v", schema)
	}
	for _, invalid := range [][]byte{
		append(append([]byte(nil), orca254Ownership...), ' '),
		[]byte(`{"format_version":1,"format_version":2}`),
		[]byte(`{"slicer_version":"2.5.3"}`),
	} {
		if _, err := LoadOrcaOwnership(invalid); err == nil {
			t.Fatal("invalid or tampered schema accepted")
		}
	}
	options, err := verifiedOrcaOptions()
	if err != nil {
		t.Fatal(err)
	}
	if len(options["inherits"].Owners) != 3 || len(options["ironing_expansion"].Sources) == 0 {
		t.Fatalf("missing shared or process provenance: %+v", options["inherits"])
	}
}

func TestOrcaOwnershipGenerationReproducible(t *testing.T) {
	root := os.Getenv("ORCA254_SOURCE_DIR")
	if root == "" {
		t.Skip("set ORCA254_SOURCE_DIR to the pinned source tree")
	}
	out, err := exec.Command("python3", "../../scripts/generate-orca-ownership.py", root).Output()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out, orca254Ownership) {
		t.Fatal("generated schema does not match the pinned schema")
	}
}

func TestRetargetProtectsVerifiedProcessOutsidePreset(t *testing.T) {
	source, req := retargetFixture(t)
	if IsProcessSetting("ironing_expansion") || req.SourceProcess.Values["ironing_expansion"] != nil {
		t.Fatal("test requires a process key absent from both earlier protection sources")
	}
	req.Machine.Values["ironing_expansion"] = json.RawMessage(`"0.8"`)
	_, _, err := RetargetProject(context.Background(), source, req)
	if err == nil || !strings.Contains(err.Error(), "ironing_expansion") {
		t.Fatalf("unlisted source process key was not protected: %v", err)
	}
	req.Ownership.Keys["ironing_expansion"] = "machine"
	_, _, err = RetargetProject(context.Background(), source, req)
	if err == nil || !strings.Contains(err.Error(), "conflicts with verified") {
		t.Fatalf("contradictory assertion accepted: %v", err)
	}
}

func TestRetargetRejectsSharedAndMismatchedSchema(t *testing.T) {
	source, req := retargetFixture(t)
	req.Ownership.Keys["inherits"] = "machine"
	_, _, err := RetargetProject(context.Background(), source, req)
	if err == nil || !strings.Contains(err.Error(), "inherits") {
		t.Fatalf("shared setting accepted: %v", err)
	}
	source, req = retargetFixture(t)
	req.Ownership.SlicerVersion = "2.5.3"
	if _, _, err := RetargetProject(context.Background(), source, req); err == nil {
		t.Fatal("mismatched schema accepted")
	}
}
