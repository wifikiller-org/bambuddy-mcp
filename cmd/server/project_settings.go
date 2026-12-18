package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type ProjectChanges struct {
	ID              int                           `json:"id" jsonschema:"Library 3MF ID; writes require an unsliced project"`
	Changes         map[string]any                `json:"changes,omitempty" jsonschema:"Up to 64 typed global process settings; get_process_profile reports definitions. print_sequence accepts by layer or by object; timelapse_type accepts 0 (instant) or 1 (smooth). Switches are JSON booleans; distances are mm. Sequential collision safety requires separate validation. tree_support_wall_count=-1 means auto; support_filament/support_interface_filament=0 means automatic, positive integers select one-based project filament positions. Global changes never remove object overrides; use explicit model_changes."`
	FilamentChanges []analysis.FilamentChange     `json:"filament_changes,omitempty" jsonschema:"Project-specific filament settings per one-based filament position (temperatures, cooling, flow, volumetric speed). Profiles and spools stay unchanged."`
	ModelChanges    []analysis.ModelSettingChange `json:"model_changes,omitempty" jsonschema:"Explicit object/part/plate changes or removals by exact IDs; existing overrides are otherwise preserved. Support and tree settings are object-only. Up to 128."`
}

type ProjectWrite struct {
	FolderTarget
	ProjectChanges
	Name      string `json:"filename" jsonschema:"New distinct unsliced .3mf filename"`
	SourceSHA string `json:"expected_source_sha256" jsonschema:"Source SHA-256 returned by preview"`
}

func digest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

type settingsPlan struct {
	Process    []analysis.SettingChange         `json:"process_changes"`
	Filament   []analysis.FilamentSettingChange `json:"filament_changes"`
	Warnings   []string                         `json:"warnings,omitempty"`
	Model      []analysis.ModelSettingDelta     `json:"model_changes,omitempty"`
	Resolution []analysis.ScopedSettingEvidence `json:"setting_provenance,omitempty"`
}

func (p settingsPlan) empty() bool {
	return len(p.Process) == 0 && len(p.Filament) == 0 && len(p.Model) == 0
}

func prepareProjectChanges(data []byte, changes map[string]any) ([]analysis.SettingChange, []byte, error) {
	if len(changes) == 0 || len(changes) > 64 {
		return nil, nil, fmt.Errorf("provide 1-64 changes")
	}
	plan, edited, err := prepareSettingsChanges(data, changes, nil, false)
	return plan.Process, edited, err
}

// prepareSettingsChanges applies process settings globally and filament
// settings to their filament position. Project-specific filament values stay
// in this project; profiles and spool assignments are not touched.
func prepareSettingsChanges(data []byte, changes map[string]any, filaments []analysis.FilamentChange, readOnly bool, modelChanges ...[]analysis.ModelSettingChange) (settingsPlan, []byte, error) {
	plan := settingsPlan{Process: []analysis.SettingChange{}, Filament: []analysis.FilamentSettingChange{}}
	var models []analysis.ModelSettingChange
	if len(modelChanges) > 0 {
		models = modelChanges[0]
	}
	if len(changes)+len(filaments)+len(models) == 0 || len(changes) > 64 || len(filaments) > 64 {
		return plan, nil, fmt.Errorf("provide up to 64 process changes, 64 filament changes and 128 model changes; at least one required")
	}
	p, err := analysis.OpenProjectArchive(data)
	if err != nil {
		return plan, nil, err
	}
	if p.Sliced && !readOnly {
		return plan, nil, fmt.Errorf("use an unsliced project; preview_editable_project reconstructs one from a sliced file or archive")
	}
	if err = p.Verify(); err != nil {
		return plan, nil, err
	}
	cfg, err := analysis.ReadProjectConfig(p)
	if err != nil {
		return plan, nil, err
	}
	explicit := map[string]bool{}
	if raw := cfg["different_settings_to_system"]; raw != nil {
		var groups []string
		if err := json.Unmarshal(raw, &groups); err != nil || len(groups) == 0 {
			return plan, nil, fmt.Errorf("invalid process override metadata")
		}
		explicit, err = analysis.ProcessOverrideKeys(groups[0])
		if err != nil {
			return plan, nil, err
		}
	}
	keys := make([]string, 0, len(changes))
	for key := range changes {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		raw, err := json.Marshal(changes[key])
		if err != nil {
			return plan, nil, fmt.Errorf("invalid value for %s: %w", key, err)
		}
		value, err := analysis.EncodeProcessSetting(key, raw)
		if err != nil {
			return plan, nil, err
		}
		if err := analysis.ValidateSupportFilament(key, value, cfg); err != nil {
			return plan, nil, err
		}
		if (key == "layer_height" || key == "initial_layer_print_height") && !analysis.LayerHeightCompatible(cfg, value) {
			return plan, nil, fmt.Errorf("%s cannot be verified against the embedded nozzle diameter", key)
		}
		before := cfg[key]
		updated, err := analysis.ProjectSettingValue(key, value, before)
		if err != nil {
			return plan, nil, err
		}
		if bytes.Equal(before, updated) && explicit[key] {
			continue
		}
		plan.Process = append(plan.Process, analysis.SettingChange{Key: key, Before: before, After: updated, OverrideAdded: !explicit[key]})
		cfg[key] = updated
	}
	if changes["print_sequence"] != nil || changes["timelapse_type"] != nil {
		if err := analysis.ValidateSequentialConfiguration(cfg); err != nil {
			return plan, nil, err
		}
	}
	plan.Filament, plan.Warnings, err = analysis.ApplyFilamentChanges(cfg, filaments)
	if err != nil {
		return plan, nil, err
	}
	if p.Sliced && readOnly {
		plan.Warnings = append(plan.Warnings, "Source has slice artifacts; reconstruct an editable copy before applying these changes.")
		if len(models) > 0 {
			return plan, nil, fmt.Errorf("model_changes on a sliced source require preview_editable_project")
		}
	}
	if plan.Filament == nil {
		plan.Filament = []analysis.FilamentSettingChange{}
	}
	replacements := map[string][]byte{}
	modelRaw, modelErr := p.Read(analysis.ModelSettingsMember)
	if len(models) > 0 {
		if modelErr != nil {
			return plan, nil, modelErr
		}
		changed, deltas, err := analysis.ApplyModelSettingChanges(modelRaw, cfg, models)
		if err != nil {
			return plan, nil, err
		}
		plan.Model = deltas
		replacements[analysis.ModelSettingsMember] = changed
		modelRaw = changed
	}
	if changes["sparse_infill_density"] != nil || changes["sparse_infill_pattern"] != nil {
		if err = validateSolidInfill(cfg); err != nil {
			return plan, nil, err
		}
	}
	processKeys := make([]string, 0, len(plan.Process))
	for _, change := range plan.Process {
		processKeys = append(processKeys, change.Key)
	}
	if err = recordOverrides(cfg, 0, processKeys); err != nil {
		return plan, nil, err
	}
	for _, change := range plan.Filament {
		if err = recordOverrides(cfg, change.Position, []string{change.Key}); err != nil {
			return plan, nil, err
		}
	}
	encoded, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return plan, nil, err
	}
	replacements[analysis.ProjectSettingsMember] = encoded
	if modelErr == nil {
		model, err := analysis.ParseModelSettings(modelRaw)
		if err != nil {
			return plan, nil, err
		}
		plan.Resolution = analysis.ResolveModelSettings(model, cfg, nil, nil)
		plan.Warnings = append(plan.Warnings, analysis.SupportConfigurationWarnings(model, cfg)...)
		encodedChanges, err := sliceProcessOverrides(changes)
		if err != nil {
			return plan, nil, err
		}
		plan.Warnings = append(plan.Warnings, analysis.ModelOverrideWarnings(model, encodedChanges)...)
	} else if p.Sliced {
		return plan, nil, modelErr
	} else {
		plan.Warnings = append(plan.Warnings, "object override/conflict analysis unavailable: "+modelErr.Error())
	}
	if readOnly || plan.empty() {
		if !p.Sliced {
			if err := p.ValidateSettingsReplacements(replacements); err != nil {
				return plan, nil, err
			}
		}
		return plan, nil, nil
	}
	updated, err := p.ReplaceSettings(replacements)
	return plan, updated, err
}

func validCopyName(sourceName, name string) error {
	if strings.EqualFold(sourceName, name) || len(name) > 200 || strings.TrimSpace(name) != name || !strings.HasSuffix(strings.ToLower(name), ".3mf") ||
		strings.HasSuffix(strings.ToLower(name), ".gcode.3mf") || strings.ContainsAny(name, "/\\:\x00\r\n") || len(name) <= 4 {
		return fmt.Errorf("provide a distinct valid unsliced .3mf filename")
	}
	return nil
}

func saveProjectCopy(ctx context.Context, c *bambuddy.Client, sourceID int, sourceName, name string, edited []byte, folder *int) (map[string]any, error) {
	if err := validCopyName(sourceName, name); err != nil {
		return nil, err
	}
	p, err := analysis.OpenProjectArchive(edited)
	if err != nil {
		return nil, err
	}
	if err := p.Verify(); err != nil {
		return nil, err
	}
	result, err := uploadVerified(ctx, c, sourceID, name, edited, folder)
	if err != nil {
		return nil, err
	}
	result["source_id"], result["requires_slicing"] = sourceID, true
	return result, nil
}

func registerProjectSettings(s *mcp.Server, c *bambuddy.Client) {
	mcp.AddTool(s, &mcp.Tool{Name: "validate_3mf", Description: "Read and check managed 3MF ZIP structure, size, CRC and project-setting JSON. Reports slice artifacts. Validation does not run the slicer.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, func(ctx context.Context, _ *mcp.CallToolRequest, in ID) (*mcp.CallToolResult, Output, error) {
		b, err := c.DownloadLimited(ctx, in.ID, analysis.ArchiveLimit())
		if err != nil {
			return nil, Output{}, err
		}
		p, err := analysis.OpenProjectArchive(b)
		if err != nil {
			return nil, Output{}, err
		}
		if err = p.Verify(); err != nil {
			return nil, Output{}, err
		}
		if _, err = analysis.ReadProjectConfig(p); err != nil {
			return nil, Output{}, err
		}
		return nil, Output{map[string]any{"sha256": digest(b), "slicing_artifacts": p.Sliced, "structure_valid": true}}, nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "preview_3mf_changes", Description: "Read-only dry run for typed process/support/tree settings, per-position filament_changes and explicit scoped model_changes on a library 3MF. Reports original/new values, provenance, shadowing warnings and source hash. Object overrides are never automatically removed. A sliced source needs reconstruction before writing. No profile, spool or hardware changes.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, func(ctx context.Context, _ *mcp.CallToolRequest, in ProjectChanges) (*mcp.CallToolResult, Output, error) {
		b, err := c.DownloadLimited(ctx, in.ID, analysis.ArchiveLimit())
		if err != nil {
			return nil, Output{}, err
		}
		plan, _, err := prepareSettingsChanges(b, in.Changes, in.FilamentChanges, true, in.ModelChanges)
		if err != nil {
			return nil, Output{}, err
		}
		return nil, Output{map[string]any{"source_id": in.ID, "source_sha256": digest(b), "changes": plan.Process, "filament_changes": plan.Filament, "warnings": plan.Warnings, "model_changes": plan.Model, "setting_provenance": plan.Resolution,
			"configuration_scope": "global_project_process; filament_changes per project position; model_changes at explicit exact targets", "validation": "passed",
			"requires_slicing": true, "slicing_note": "Filament changes take effect when slicing with embedded project settings (slice_model with explicit filaments, no resolution)."}}, nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "patch_3mf_settings", Description: "Create one new library 3MF with previewed process, per-position filament and explicit scoped model_changes; verify exact stored bytes by independent readback. Requires unchanged preview source hash, distinct filename and Library upload rights. Existing files and unrequested overrides are preserved.", Annotations: &mcp.ToolAnnotations{DestructiveHint: new(bool)}}, func(ctx context.Context, _ *mcp.CallToolRequest, in ProjectWrite) (*mcp.CallToolResult, Output, error) {
		b, err := c.DownloadLimited(ctx, in.ID, analysis.ArchiveLimit())
		if err != nil {
			return nil, Output{}, err
		}
		if digest(b) != in.SourceSHA {
			return nil, Output{}, fmt.Errorf("source hash differs; preview again")
		}
		plan, edited, err := prepareSettingsChanges(b, in.Changes, in.FilamentChanges, false, in.ModelChanges)
		if err != nil {
			return nil, Output{}, err
		}
		if plan.empty() {
			return nil, Output{}, fmt.Errorf("no changes")
		}
		sourceName, err := exportName(ctx, c, in.ID)
		if err != nil {
			return nil, Output{}, err
		}
		result, err := saveProjectCopy(ctx, c, in.ID, sourceName, in.Name, edited, in.FolderID)
		return nil, Output{result}, err
	})
}

// different_settings_to_system holds escaped key lists: the process preset
// first, then one per filament position, then the printer preset. Existing
// bytes of each list are kept while new keys are appended.
func recordOverrides(cfg map[string]json.RawMessage, group int, keys []string) error {
	if len(keys) == 0 {
		return nil
	}
	const key = "different_settings_to_system"
	var filaments []json.RawMessage
	if raw, ok := cfg["filament_settings_id"]; ok && json.Unmarshal(raw, &filaments) != nil {
		return fmt.Errorf("invalid embedded filament list")
	}
	var groups []json.RawMessage
	if raw, ok := cfg[key]; ok {
		if json.Unmarshal(raw, &groups) != nil || len(groups) < 1 {
			return fmt.Errorf("invalid process override metadata")
		}
	} else {
		groups = make([]json.RawMessage, len(filaments)+2)
		for i := range groups {
			groups[i] = json.RawMessage(`""`)
		}
	}
	if group > 0 && (len(groups) != len(filaments)+2 || group > len(filaments)) {
		return fmt.Errorf("filament override metadata has %d groups for %d filaments; the position mapping is ambiguous", len(groups), len(filaments))
	}
	var current *string
	if json.Unmarshal(groups[group], &current) != nil || current == nil {
		return fmt.Errorf("invalid escaped override list")
	}
	existing, err := analysis.ProcessOverrideKeys(*current)
	if err != nil {
		return err
	}
	value := *current
	for _, k := range keys {
		if existing[k] {
			continue
		}
		existing[k] = true
		if value != "" {
			value += ";"
		}
		value += k
	}
	groups[group], _ = json.Marshal(value)
	cfg[key], err = json.Marshal(groups)
	return err
}

func validateSolidInfill(cfg map[string]json.RawMessage) error {
	var rawDensity string
	if raw := cfg["sparse_infill_density"]; raw != nil {
		if json.Unmarshal(raw, &rawDensity) != nil {
			return fmt.Errorf("cannot verify embedded infill density")
		}
	} else {
		return nil
	}
	density, err := strconv.ParseFloat(strings.TrimSuffix(rawDensity, "%"), 64)
	if err != nil {
		return fmt.Errorf("cannot verify embedded infill density")
	}
	if density < 100-1e-4 {
		return nil
	}
	var pattern string
	if json.Unmarshal(cfg["sparse_infill_pattern"], &pattern) != nil {
		return fmt.Errorf("100%% infill requires a known compatible pattern")
	}
	// Bambu validates 100% sparse infill against its top-surface pattern enum.
	switch pattern {
	case "concentric", "zig-zag", "monotonic", "monotonicline", "globalmonotonicline", "alignedrectilinear", "hilbertcurve", "archimedeanchords", "octagramspiral":
		return nil
	}
	return fmt.Errorf("infill pattern %q does not support 100%% density", pattern)
}

func sliceProcessOverrides(changes map[string]any) (map[string]string, error) {
	if len(changes) > 64 {
		return nil, fmt.Errorf("provide up to 64 process_overrides")
	}
	out := make(map[string]string, len(changes))
	for key, value := range changes {
		raw, err := json.Marshal(value)
		if err != nil {
			return nil, fmt.Errorf("invalid value for %s: %w", key, err)
		}
		encoded, err := analysis.EncodeProcessSetting(key, raw)
		if err != nil {
			return nil, err
		}
		out[key] = encoded
	}
	return out, nil
}

func validateSliceProcessOverrides(overrides map[string]string, nozzle string, process map[string]json.RawMessage) error {
	nozzles, _ := json.Marshal([]string{nozzle})
	for _, key := range []string{"layer_height", "initial_layer_print_height"} {
		if height, set := overrides[key]; set && !analysis.LayerHeightCompatible(map[string]json.RawMessage{"nozzle_diameter": nozzles}, height) {
			return fmt.Errorf("%s %s mm exceeds the compatible layer height for the selected %s mm nozzle", key, height, nozzle)
		}
	}
	if overrides["print_sequence"] != "" || overrides["timelapse_type"] != "" {
		final := map[string]json.RawMessage{"print_sequence": process["print_sequence"], "timelapse_type": process["timelapse_type"]}
		for _, key := range []string{"print_sequence", "timelapse_type"} {
			if value, ok := overrides[key]; ok {
				final[key], _ = json.Marshal(value)
			}
		}
		if err := analysis.ValidateSequentialConfiguration(final); err != nil {
			return err
		}
	}
	const density = "sparse_infill_density"
	const pattern = "sparse_infill_pattern"
	if overrides[density] == "" && overrides[pattern] == "" {
		return nil
	}
	final := map[string]json.RawMessage{density: process[density], pattern: process[pattern]}
	for _, key := range []string{density, pattern} {
		if value, ok := overrides[key]; ok {
			final[key], _ = json.Marshal(value)
		}
	}
	if len(final[density]) == 0 {
		return fmt.Errorf("selected process infill density could not be verified; supply sparse_infill_density explicitly")
	}
	var numeric json.Number
	if json.Unmarshal(final[density], &numeric) == nil && len(final[density]) > 0 && final[density][0] != '"' && numeric != "" {
		final[density], _ = json.Marshal(numeric.String())
	}
	if err := validateSolidInfill(final); err != nil {
		return fmt.Errorf("final selected process infill: %w", err)
	}
	return nil
}
