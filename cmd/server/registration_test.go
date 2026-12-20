package main

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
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
 list_cameras get_camera_status get_camera_snapshot analyze_camera_image
 preview_filament_profile_attachment preview_ams_assignment preview_model_settings_changes patch_model_settings validate_3mf preview_3mf_changes patch_3mf_settings export_3mf get_server_info get_printer_status get_printer_configuration
 get_printer_storage list_printer_files analyze_printer_storage cleanup_printer_storage
 assign_spool_k_profile compare_job_report compare_model_settings compare_settings recover_slice_journal
 create_folder create_spool delete_file delete_folder get_layer_preview get_layer_statistics
 get_standard_filament_profile clone_filament_profile patch_local_filament_profile delete_local_filament_profile
 get_local_filament_profile get_plate_preview get_slice_report get_slice_status get_spool
 get_geometry_capabilities preview_geometry_edit
 import_3mf inspect_3mf inspect_geometry inspect_model_settings list_ams_slots
 inspect_project_instances preview_instance_transform patch_instance_transform
 preview_project_plate_change patch_project_plate validate_project_geometry
 preview_instance_duplication patch_instance_duplication preview_auto_arrange patch_auto_arrange
 list_filament_profiles list_files list_folders list_printer_k_profiles list_printers
 list_profile_defaults list_profiles list_spool_filament_presets list_spool_k_profiles
 list_spools move_file rename_file rename_folder preview_empty_folder_cleanup resolve_spool_filament_profile save_local_filament_profile
 save_spool_as_profile_default search_spools set_spool_filament_preset set_spool_filament_presets_batch slice_model
 update_spool update_spool_weight update_spool_weights_batch validate_ams_mapping validate_filament_profile_import
 list_suppliers get_supplier create_supplier update_supplier delete_supplier
 list_spool_suppliers assign_spool_supplier update_spool_supplier remove_spool_supplier assign_spool_suppliers_batch
 validate_slice_filament_profiles validate_sequential_print verify_filament_profile_import
 list_projects get_project create_project update_project delete_project
 get_project_cover set_project_cover remove_project_cover
 list_project_folders add_project_folder remove_project_folder create_project_folder
 list_project_files get_project_file add_project_file remove_project_file update_project_file download_project_file upload_project_file
 list_project_prints add_project_print remove_project_print get_project_file_progress get_project_print_runs
 list_project_bom add_project_bom_item update_project_bom_item delete_project_bom_item
 list_project_templates create_project_template create_project_from_template get_project_timeline
 export_project import_project import_project_file
 list_archives get_archive get_archive_print_runs get_archive_image inspect_archive_3mf get_print_errors
 preview_editable_project create_editable_project
 preview_merge_3mf_projects merge_3mf_projects
 preview_reconstruct_3mf_project reconstruct_3mf_project compare_sliced_gcode
 list_process_profiles get_process_profile compare_process_profiles save_local_process_profile delete_local_process_profile`)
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
	info, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_server_info", Arguments: map[string]any{}})
	if err != nil || info.IsError {
		t.Fatalf("get_server_info: %v %v", err, info)
	}
	count := info.StructuredContent.(map[string]any)["data"].(map[string]any)["tool_count"]
	if count != json.Number(strconv.Itoa(len(want))) {
		t.Fatalf("get_server_info reports %v tools, %d registered", count, len(want))
	}
	storage := info.StructuredContent.(map[string]any)["data"].(map[string]any)["printer_storage"].(map[string]any)
	if storage["cleanup_execution"] != "unsupported" || storage["direct_printer_connection"] != false {
		t.Fatalf("unsafe storage capabilities: %v", storage)
	}
}
