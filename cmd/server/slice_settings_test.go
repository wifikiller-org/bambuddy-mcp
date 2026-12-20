package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

func TestSliceBedTypeWithRepeatedSpoolAssignments(t *testing.T) {
	const printer = "Bambu Lab A1 0.4 nozzle"
	const filament = "SUNLU PETG @BBL A1"
	const process = "0.16mm High Quality @BBL A1"
	original := projectFixture(t, map[string]string{
		"3D/3dmodel.model":             cliCubeModel(),
		analysis.ModelSettingsMember:   `<config><object id="1"><metadata key="name" value="Cube"/></object><plate><metadata key="plater_id" value="1"/><model_instance><metadata key="object_id" value="1"/><metadata key="instance_id" value="0"/></model_instance></plate></config>`,
		analysis.ProjectSettingsMember: `{"curr_bed_type":"Textured PEI Plate","textured_plate_temp":["70","70","70","70","70"]}`,
	})
	requests := make(chan map[string]json.RawMessage, 2)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/library/files/35/download":
			w.Write(original)
		case "/api/v1/slicer/preset-values":
			fmt.Fprint(w, `{"resolved":false}`)
		case "/api/v1/slicer/presets":
			fmt.Fprintf(w, `{"standard":{"printer":[{"name":%q,"id":%q}],"filament":[{"id":%q,"name":%q,"filament_type":"PETG","compatible_printers":[%q]}]}}`, printer, printer, filament, filament, printer)
		case "/api/v1/inventory/spools/7":
			fmt.Fprint(w, `{"material":"PETG","rgba":"ffffffFF"}`)
		case "/api/v1/inventory/spools/7/filament-presets":
			fmt.Fprintf(w, `[{"printer_model":"A1","nozzle_diameter":"0.4","slicer_filament":%q,"slicer_filament_name":%q}]`, filament, filament)
		case "/api/v1/inventory/profile-defaults":
			fmt.Fprint(w, `[]`)
		case "/api/v1/library/files/35/slice":
			var payload map[string]json.RawMessage
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Error(err)
				http.Error(w, "invalid payload", 400)
				return
			}
			requests <- payload
			fmt.Fprint(w, `{"job_id":3}`)
		case "/api/v1/slice-jobs/3":
			fmt.Fprint(w, `{"job_id":3,"source_id":35,"kind":"library_file","created_at":"2026-11-29T16:19:44Z","status":"completed"}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := newMCPServer(bambuddy.New(upstream.URL, "test")).Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client, err := mcp.NewClient(&mcp.Implementation{Name: "slice-test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	for _, embedded := range []bool{false, true} {
		selection := Preset{Source: "standard", ID: filament}
		in := map[string]any{
			"id": 35, "plate": 0, "printer": Preset{"standard", printer},
			"process": Preset{"standard", process},
		}
		if embedded {
			in["filaments"] = []Preset{selection}
		} else {
			in["process_overrides"] = map[string]any{"layer_height": 0.16, "enable_support": true, "brim_type": "outer_only", "brim_width": 5, "print_sequence": "by object", "timelapse_type": "0", "enable_prime_tower": false}
			in["resolution"] = SpoolResolution{PrinterModel: "A1", Nozzle: "0.4", Spools: []SpoolSelection{{ID: 7}, {ID: 7}, {ID: 7}, {ID: 7}, {ID: 7}}}
		}
		result, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "slice_model", Arguments: in})
		if err != nil || result.IsError {
			if result != nil {
				for _, content := range result.Content {
					if msg, ok := content.(*mcp.TextContent); ok {
						t.Log(msg.Text)
					}
				}
			}
			t.Fatalf("slice_model: %+v %v", result, err)
		}
		payload := <-requests
		if string(payload["use_embedded_settings"]) != fmt.Sprint(embedded) ||
			string(payload["plate"]) != "0" || string(payload["auto_arrange"]) != "false" || string(payload["auto_orient"]) != "false" {
			t.Fatalf("unexpected slice flags: %s", payload)
		}
		if embedded {
			if payload["bed_type"] != nil {
				t.Fatalf("legacy request sent a plate override: %s", payload["bed_type"])
			}
			continue
		}
		if string(payload["process_overrides"]) != `{"brim_type":"outer_only","brim_width":"5","enable_prime_tower":"0","enable_support":"1","layer_height":"0.16","print_sequence":"by object","timelapse_type":"0"}` ||
			string(payload["filament_colours"]) != `["#FFFFFF","#FFFFFF","#FFFFFF","#FFFFFF","#FFFFFF"]` {
			t.Fatalf("unexpected settings or color payload: %s", payload)
		}
		data := result.StructuredContent.(map[string]any)["data"].(map[string]any)
		warnings, ok := data["warnings"].([]any)
		if !ok || len(warnings) == 0 || !strings.Contains(fmt.Sprint(warnings), "not all embedded project values") {
			t.Fatalf("missing process precedence warning: %v", data)
		}
		var filaments []Preset
		if string(payload["bed_type"]) != `"Textured PEI Plate"` ||
			json.Unmarshal(payload["filament_presets"], &filaments) != nil || len(filaments) != 5 {
			t.Fatalf("unexpected spool payload: %s", payload)
		}
		for _, actual := range filaments {
			if actual != selection {
				t.Fatalf("unexpected filament %+v", actual)
			}
		}
	}
}

func TestProjectSliceBedType(t *testing.T) {
	for input, want := range map[string]string{
		`{}`:                                   "",
		`{"curr_bed_type":"Smooth PEI Plate"}`: "High Temp Plate",
		`{"curr_bed_type":"Cool Plate (SuperTack)"}`: "Supertack Plate",
	} {
		if got, err := projectSliceBedType([]byte(input)); err != nil || got != want {
			t.Errorf("%s returned %q, %v", input, got, err)
		}

	}
	for _, input := range []string{`[]`, `{"curr_bed_type":[]}`, `{"curr_bed_type":"unrecognised"}`} {
		if _, err := projectSliceBedType([]byte(input)); err == nil {
			t.Errorf("accepted %s", input)
		}
	}
}

func TestSlicePreservationRequestFailsBeforeUpstreamAccess(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected upstream request: %s %s", r.Method, r.URL.Path)
		http.Error(w, "unexpected request", http.StatusInternalServerError)
	}))
	defer upstream.Close()
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := newMCPServer(bambuddy.New(upstream.URL, "test")).Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client, err := mcp.NewClient(&mcp.Implementation{Name: "preservation-test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	for _, args := range []map[string]any{
		{"id": 354, "plate": 1, "printer": Preset{"standard", "Bambu Lab A1 0.4 nozzle"}, "process": Preset{"standard", "0.20mm Standard @BBL A1"}, "filaments": []Preset{{"standard", "SUNLU PETG @BBL A1"}}, "preserve_process_settings": true},
		{"id": 354, "plate": 1, "printer": Preset{"standard", "Bambu Lab A1 0.4 nozzle"}, "process": Preset{"standard", "0.20mm Standard @BBL A1"}, "resolution": SpoolResolution{PrinterModel: "A1", Nozzle: "0.4", Spools: []SpoolSelection{{ID: 11}}}, "bed_type": "Textured PEI Plate", "preserve_process_settings": true},
	} {
		result, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "slice_model", Arguments: args})
		if err != nil || result == nil || !result.IsError {
			t.Fatalf("preservation request must fail: result=%+v err=%v", result, err)
		}
		if len(result.Content) != 1 {
			t.Fatalf("missing fail-closed explanation: %+v", result.Content)
		}
		text, ok := result.Content[0].(*mcp.TextContent)
		if !ok || !strings.Contains(text.Text, "no slice was submitted") {
			t.Fatalf("missing fail-closed explanation: %+v", result.Content)
		}
	}
}
