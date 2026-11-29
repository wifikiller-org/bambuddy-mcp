package main

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

func TestRegisterGcodeTools(t *testing.T) {
	s := mcp.NewServer(&mcp.Implementation{Name: "schema-test", Version: "0.0.0"}, nil)
	c := bambuddy.New("http://localhost:8000", "test")
	registerGcode(s, c)
}

func TestRegisterOtherToolGroups(t *testing.T) {
	s := mcp.NewServer(&mcp.Implementation{Name: "schema-test", Version: "0.0.0"}, nil)
	c := bambuddy.New("http://localhost:8000", "test")
	registerInspection(s, c)
	registerImport(s, c)
	registerLibrary(s, c)
}

func TestProductionToolAllowlist(t *testing.T) {
	ctx := context.Background()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	server := newMCPServer(bambuddy.New("http://localhost:8000", "test"))
	serverSession, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer serverSession.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "registration-test", Version: "1"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	want := strings.Fields(`
 preview_filament_profile_attachment preview_ams_assignment preview_model_settings_changes patch_model_settings validate_3mf preview_3mf_changes patch_3mf_settings export_3mf get_server_info get_printer_status get_printer_configuration
 assign_spool_k_profile compare_job_report compare_model_settings compare_settings
 create_folder create_spool delete_file get_layer_preview get_layer_statistics
 get_local_filament_profile get_plate_preview get_slice_report get_slice_status get_spool
 import_3mf inspect_3mf inspect_geometry inspect_model_settings list_ams_slots
 inspect_project_instances preview_instance_transform patch_instance_transform
 preview_project_plate_change patch_project_plate validate_project_geometry
 list_filament_profiles list_files list_folders list_printer_k_profiles list_printers
 list_profile_defaults list_profiles list_spool_filament_presets list_spool_k_profiles
 list_spools move_file resolve_spool_filament_profile save_local_filament_profile
 save_spool_as_profile_default search_spools set_spool_filament_preset slice_model
 update_spool update_spool_weight validate_ams_mapping validate_filament_profile_import
 validate_slice_filament_profiles verify_filament_profile_import`)
	var got []string
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, tool.Name)
	}
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(want, got) {
		t.Fatalf("tool list mismatch\nwant %v\n got %v", want, got)
	}
}
