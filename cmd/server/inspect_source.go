package main

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type InspectSourceInput struct {
	SourceRef
	IncludeAllSettings bool `json:"include_all_settings,omitempty" jsonschema:"Return every embedded project setting instead of the grouped summary"`
	LayerStatsPlate    int  `json:"layer_statistics_plate,omitempty" jsonschema:"One-based sliced plate for a G-code layer summary"`
}

var settingGroups = []struct {
	name    string
	pattern *regexp.Regexp
}{
	{"profiles", regexp.MustCompile(`^(printer_settings_id|print_settings_id|filament_settings_id|printer_model|version|inherits|different_settings_to_system|filament_vendor|filament_type|filament_colour|nozzle_diameter|curr_bed_type|filament_self_index|filament_extruder_variant)$`)},
	{"quality", regexp.MustCompile(`^(layer_height|initial_layer_print_height|seam_position|line_width|outer_wall_line_width|wall_generator|wall_sequence)$`)},
	{"strength", regexp.MustCompile(`^(wall_loops|top_shell_layers|bottom_shell_layers|top_shell_thickness|bottom_shell_thickness|sparse_infill_density|sparse_infill_pattern|internal_solid_infill_pattern|top_surface_pattern|bottom_surface_pattern|infill_wall_overlap|infill_direction)$`)},
	{"support", regexp.MustCompile(`^(enable_support|support_.*|tree_support_.*|raft_.*)$`)},
	{"speed", regexp.MustCompile(`^(.*_speed|enable_overhang_speed)$`)},
	{"cooling", regexp.MustCompile(`^(fan_.*|overhang_fan_.*|enable_overhang_bridge_fan|close_fan_the_first_x_layers|full_fan_speed_layer|slow_down_.*|additional_cooling_fan_speed|reduce_fan_stop_start_freq)$`)},
	{"temperature_and_material", regexp.MustCompile(`^(nozzle_temperature.*|.*_plate_temp.*|filament_max_volumetric_speed|filament_flow_ratio|pressure_advance|enable_pressure_advance|filament_density|filament_diameter)$`)},
	{"brim_and_prime_tower", regexp.MustCompile(`^(brim_.*|enable_prime_tower|prime_tower_.*|wipe_tower_.*)$`)},
	{"machine", regexp.MustCompile(`^(printable_area|printable_height|bed_exclude_area|extruder_type|nozzle_type)$`)},
}

func groupedSettings(cfg map[string]json.RawMessage) map[string]map[string]any {
	out := map[string]map[string]any{}
	for key, raw := range cfg {
		for _, g := range settingGroups {
			if g.pattern.MatchString(key) {
				if out[g.name] == nil {
					out[g.name] = map[string]any{}
				}
				var v any
				json.Unmarshal(raw, &v)
				out[g.name][key] = v
				break
			}
		}
	}
	return out
}

func section(v any, err error) any {
	if err != nil {
		return notAvailable(err.Error())
	}
	return v
}

func inspectSource(ctx context.Context, c *bambuddy.Client, in InspectSourceInput) (any, error) {
	data, meta, err := loadSource(ctx, c, in.SourceRef)
	if err != nil {
		return nil, err
	}
	return inspect3MF(ctx, data, meta, in)
}

func inspect3MF(ctx context.Context, data []byte, meta loadedSource, in InspectSourceInput) (any, error) {
	p, err := analysis.OpenSourceArchive(data)
	if err != nil {
		return nil, fmt.Errorf("invalid 3MF package: %w", err)
	}
	if err = p.Verify(); err != nil {
		return nil, err
	}
	members, _ := analysis.PackageMembers(data)
	previews, gcode := []string{}, []string{}
	for _, m := range members {
		lower := strings.ToLower(m.Name)
		switch {
		case strings.HasSuffix(lower, ".png") || strings.HasSuffix(lower, ".jpg"):
			previews = append(previews, m.Name)
		case strings.HasSuffix(lower, ".gcode"):
			gcode = append(gcode, m.Name)
		}
	}
	out := map[string]any{"source": meta, "package": map[string]any{"contains_slicing_artifacts": p.Sliced, "members": members, "previews": previews, "gcode_members": gcode,
		"editable": !p.Sliced, "reconstruction": "preview_editable_project removes slicing artifacts while keeping the project data"}}
	cfg, cfgErr := analysis.ReadProjectConfig(p)
	if cfgErr == nil {
		if in.IncludeAllSettings {
			out["settings"] = cfg
		} else {
			out["settings"] = groupedSettings(cfg)
			out["settings_count"] = len(cfg)
		}
	} else {
		out["settings"] = notAvailable(cfgErr.Error())
	}
	model, modelErr := analysis.ReadInspectableModelSettings(data)
	out["model_settings"] = section(model, modelErr)
	out["support_parameter_definition_version"] = analysis.SupportDefinitionVersion
	for _, member := range members {
		if member.Name == "Metadata/filament_sequence.json" {
			sequence, err := p.Read(member.Name)
			var value any
			if err == nil {
				err = json.Unmarshal(sequence, &value)
			}
			out["filament_sequence"] = section(value, err)
			out["filament_sequence_editing"] = "read-only; preserved byte-for-byte by reconstruction without selection; sequence editing is not exposed"
		}
	}
	layout, layoutErr := analysis.InspectProjectInstances(data, p)
	if layoutErr != nil {
		out["instances"] = notAvailable("model geometry or plate assignment could not be established: " + layoutErr.Error())
	} else {
		names := map[string]string{}
		parts := map[string][]map[string]any{}
		if modelErr == nil {
			for _, o := range model.Objects {
				names[o.ID] = o.Settings["name"]
				for _, part := range o.Parts {
					parts[o.ID] = append(parts[o.ID], map[string]any{"part_id": part.ID, "subtype": part.Subtype, "name": part.Settings["name"], "overrides": overridesOnly(part.Settings)})
				}
			}
		}
		rows := []map[string]any{}
		for _, instance := range layout.Instances {
			id := fmt.Sprint(instance.ObjectID)
			rows = append(rows, map[string]any{"object_id": instance.ObjectID, "instance_id": instance.InstanceID, "name": names[id], "plate_id": instance.PlateID,
				"position_mm": instance.Position, "plate_position_mm": instance.PlatePosition, "dimensions_mm": instance.Dimensions,
				"rotation_xyz_degrees": instance.Rotation, "transform_3mf": instance.Transform, "plate_bounds_mm": instance.PlateBounds, "parts": parts[id]})
		}
		out["plates"] = layout.Plates
		out["instances"] = rows
		out["id_scope"] = fmt.Sprintf("object_id and instance_id are valid only for %s %d (sha256 %s)", meta.Type, meta.ID, meta.SHA256)
		validation, err := analysis.ValidateProjectLayout(layout, p, 0)
		out["geometry_validation"] = section(validation, err)
	}
	paint, err := analysis.Paint(data)
	out["painting"] = section(paint, err)
	if p.Sliced {
		report, err := analysis.Parse(data)
		if err == nil {
			report.AddLayerEvidence(ctx, data)
		}
		out["slice_report"] = section(report, err)
		labels, err := analysis.SlicedObjectLabels(data)
		out["sliced_object_labels"] = section(labels, err)
		if len(gcode) > 0 {
			first := map[string]string{}
			if g, err := analysis.PlateGcode(data, plateFromName(gcode[0])); err == nil {
				first = analysis.GCodeConfigBlock(g)
			}
			out["gcode_config_block_keys"] = len(first)
		}
	} else {
		out["slice_report"] = notAvailable("project contains no slice result")
	}
	if in.LayerStatsPlate > 0 {
		g, err := analysis.PlateGcode(data, in.LayerStatsPlate)
		if err != nil {
			out["layer_statistics"] = notAvailable(err.Error())
		} else if report, _, err := analysis.ParseLayers(ctx, g, 0); err != nil {
			out["layer_statistics"] = notAvailable(err.Error())
		} else {
			maxZ := 0.0
			for _, l := range report.Layers {
				if l.Z > maxZ {
					maxZ = l.Z
				}
			}
			out["layer_statistics"] = map[string]any{"plate": in.LayerStatsPlate, "layers": len(report.Layers), "max_z_mm": maxZ,
				"support_layers": report.SupportLayers, "support_path_mm": report.SupportTotalMM, "unsupported_arc_moves": report.UnsupportedArcs, "notes": report.Notes,
				"model_layers": report.ModelLayers, "model_path_mm": report.ModelTotalMM, "first_model_extrusion_z_mm": report.FirstModelZ,
				"raft_evidence": report.RaftState, "raft_present": report.RaftPresent, "explicit_raft_marker_layers": report.RaftLayers,
				"explicit_raft_z_mm": report.RaftZ, "explicit_raft_path_mm": report.RaftTotalMM, "brim_path_mm": report.BrimTotalMM}
		}
	}
	return out, nil
}

func plateFromName(name string) int {
	var plate int
	fmt.Sscanf(strings.TrimPrefix(name, "Metadata/plate_"), "%d", &plate)
	return plate
}

func overridesOnly(settings map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range settings {
		switch k {
		case "name", "matrix", "source_file", "source_object_id", "source_volume_id", "source_offset_x", "source_offset_y", "source_offset_z", "mesh_stat":
			continue
		}
		out[k] = v
	}
	return out
}

func sortedKeys[M ~map[string]V, V any](m M) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
