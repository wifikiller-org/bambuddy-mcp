package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/testfixtures"
)

func TestReconstructMCPPreviewAndVerifiedWrite(t *testing.T) {
	for _, mode := range []string{"success", "source changed", "wrong result hash", "collision", "same source"} {
		t.Run(mode, func(t *testing.T) {
			src := testfixtures.SlicedProject()
			delete(src, "Metadata/vendor_extension.bin")
			testfixtures.UseUniqueMeshIDs(src)
			src["3D/3dmodel.model"] = strings.Replace(src["3D/3dmodel.model"], "0 1 0 -1 0 0 0 0 1 150 100 0", "0 1 0 -1 0 0 0 0 1 150 100 -2", 1)
			src[analysis.ModelSettingsMember] = strings.Replace(src[analysis.ModelSettingsMember], `subtype="modifier_part"`, `subtype="support_blocker"`, 1)
			src[analysis.ProjectSettingsMember] = strings.Replace(src[analysis.ProjectSettingsMember], `"printable_height": "256",`, `"printable_height": "256", "independent_support_layer_height":"1",`, 1)
			const used = "; independent_support_layer_height = 0\n"
			src["Metadata/plate_1.gcode"] = strings.Replace(src["Metadata/plate_1.gcode"], "; CONFIG_BLOCK_END", used+"; CONFIG_BLOCK_END", 1)
			src["Metadata/plate_2.gcode"] = "; CONFIG_BLOCK_START\n" + used + "; CONFIG_BLOCK_END\n" + src["Metadata/plate_2.gcode"]
			source := testfixtures.Zip(src)
			mock := &archiveMock{t: t, sliced: source, uploads: map[int][]byte{}, names: map[int]string{}}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { mock.serve(w, r) }))
			t.Cleanup(srv.Close)
			session, ctx := projectTestSession(t, srv.URL)
			input := map[string]any{
				"geometry_source": map[string]any{"source_type": "library", "source_id": 56},
				"settings_source": map[string]any{"source_type": "archive", "source_id": 14},
				"folder_id":       40, "filename": "Reconstructed.3mf", "accept_untransferred_object_overrides": true,
			}
			if mode == "same source" {
				input["settings_source"] = input["geometry_source"]
				if got := callToolError(t, session, ctx, "preview_reconstruct_3mf_project", input); !strings.Contains(got, "different sources") {
					t.Fatal(got)
				}
				return
			}
			preview := callProjectTest(t, session, ctx, "preview_reconstruct_3mf_project", input)
			if preview["state"] != "ready" || len(mock.writes) != 0 {
				t.Fatalf("preview not ready or wrote data: %+v; %v", preview, mock.writes)
			}
			hashes := []string{}
			for _, s := range preview["sources"].([]any) {
				hashes = append(hashes, s.(map[string]any)["sha256"].(string))
			}
			input["expected_source_sha256"], input["expected_result_sha256"] = hashes, preview["result_sha256"]
			switch mode {
			case "source changed":
				mock.sliced = []byte("changed")
				if got := callToolError(t, session, ctx, "reconstruct_3mf_project", input); !strings.Contains(got, "SHA-256 differs") {
					t.Fatal(got)
				}
			case "wrong result hash":
				input["expected_result_sha256"] = "invalid"
				if got := callToolError(t, session, ctx, "reconstruct_3mf_project", input); !strings.Contains(got, "result SHA-256 differs") {
					t.Fatal(got)
				}
			case "collision":
				input["filename"] = "existing.3mf"
				if out := callProjectTest(t, session, ctx, "reconstruct_3mf_project", input); out["state"] != "blocked" {
					t.Fatal(out)
				}
			default:
				out := callProjectTest(t, session, ctx, "reconstruct_3mf_project", input)
				copy := out["copy"].(map[string]any)
				if out["state"] != "verified" || out["originals"] != "unchanged" || copy["sha256"] != preview["result_sha256"] || digest(mock.uploads[70]) != copy["sha256"] {
					t.Fatalf("bad readback: %+v", out)
				}
				a, err := analysis.OpenProjectArchive(mock.uploads[70])
				if err != nil || a.Sliced {
					t.Fatalf("result not editable: %v", err)
				}
				cfg, err := analysis.ReadProjectConfig(a)
				if err != nil || string(cfg["independent_support_layer_height"]) != `"0"` {
					t.Fatalf("uploaded project did not keep recorded support layer height behavior: %v, %v", cfg["independent_support_layer_height"], err)
				}
			}
			if mode != "success" && len(mock.writes) != 0 {
				t.Fatalf("unexpected writes: %v", mock.writes)
			}
		})
	}
}
