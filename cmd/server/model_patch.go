package main

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type ModelPatch struct {
	ID     int                  `json:"id" jsonschema:"Unsliced library 3MF ID"`
	Target analysis.ModelTarget `json:"target" jsonschema:"Object ID, optionally part ID, or an exclusive plate ID from inspect_model_settings"`
	Key    string               `json:"key" jsonschema:"Supported setting at the requested scope. Support/tree parameters are object-only; tree_support_wall_count=-1 is automatic; support_filament and support_interface_filament use 0=automatic or an existing one-based project position, not AMS or spool IDs."`
	Value  any                  `json:"value,omitempty" jsonschema:"Typed new value, or omit when removing an override"`
	Remove bool                 `json:"remove,omitempty" jsonschema:"Remove the explicit override and defer inheritance to the slicer"`
}

type ModelPatchWrite struct {
	FolderTarget
	ModelPatch
	Name      string `json:"filename" jsonschema:"Distinct new .3mf filename"`
	SourceSHA string `json:"expected_source_sha256" jsonschema:"Exact hash from dry run"`
}

func prepareModelPatch(data []byte, in ModelPatch) (map[string]any, []byte, error) {
	t := in.Target
	if (t.ObjectID == "") == (t.PlateID == "") || (t.PartID != "" && t.ObjectID == "") {
		return nil, nil, fmt.Errorf("select exactly one object, part or plate")
	}
	if in.Remove == (in.Value != nil) {
		return nil, nil, fmt.Errorf("supply a value or request removal")
	}
	p, err := analysis.OpenProjectArchive(data)
	if err != nil {
		return nil, nil, err
	}
	if p.Sliced {
		return nil, nil, fmt.Errorf("use an unsliced project")
	}
	if err = p.Verify(); err != nil {
		return nil, nil, err
	}
	project, err := analysis.ReadProjectConfig(p)
	if err != nil {
		return nil, nil, err
	}
	raw, err := p.Read(analysis.ModelSettingsMember)
	if err != nil {
		return nil, nil, err
	}
	before, err := analysis.ReadModelSettings(data)
	if err != nil {
		return nil, nil, err
	}
	if !in.Remove && in.Key == "extruder" && t.PartID != "" {
		for _, object := range before.Objects {
			if object.ID == t.ObjectID && len(object.Parts) == 1 {
				return nil, nil, fmt.Errorf("set extruder at object scope for a single-part object")
			}
		}
	}
	var newValue *string
	if !in.Remove {
		rawValue, err := json.Marshal(in.Value)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid override value: %w", err)
		}
		value, err := analysis.EncodeModelOverride(t, in.Key, rawValue, project)
		if err != nil {
			return nil, nil, err
		}
		newValue = &value
	} else if !analysis.SupportedModelOverride(t, in.Key) {
		return nil, nil, fmt.Errorf("unsupported removable override")
	}
	changed, old, err := analysis.ReplaceModelOverride(raw, t, in.Key, newValue)
	if err != nil {
		return nil, nil, err
	}
	edited, err := p.Replace(analysis.ModelSettingsMember, changed)
	if err != nil {
		return nil, nil, err
	}
	after, err := analysis.ReadModelSettings(edited)
	if err != nil {
		return nil, nil, err
	}
	diff := analysis.CompareModels(before, after)
	if len(diff.Differences) != 1 {
		return nil, nil, fmt.Errorf("model comparison did not return exactly one override difference")
	}
	globalKey := in.Key
	if t.PlateID != "" && in.Key == "bed_type" {
		globalKey = "curr_bed_type"
	}
	return map[string]any{"source_sha256": digest(data), "target": t, "key": in.Key, "old_override": old, "new_override": newValue, "comparison": diff,
		"global_value": project[globalKey], "setting_provenance": after.SettingProvenance, "original_setting_provenance": before.SettingProvenance,
		"effective_value": "unknown: recorded configuration inheritance is not per-object effective slicer or path evidence"}, edited, nil
}

func registerModelPatch(s *mcp.Server, c *bambuddy.Client) {
	mcp.AddTool(s, &mcp.Tool{Name: "preview_model_settings_changes", Description: "Read-only preview of one supported Bambu object, part, modifier or plate override using exact IDs from inspect_model_settings. Reports the recorded change and global value. Slicing determines the effective setting.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, func(ctx context.Context, _ *mcp.CallToolRequest, in ModelPatch) (*mcp.CallToolResult, Output, error) {
		data, err := c.DownloadLimited(ctx, in.ID, analysis.ArchiveLimit())
		if err != nil {
			return nil, Output{}, err
		}
		v, _, err := prepareModelPatch(data, in)
		return nil, Output{v}, err
	})
	mcp.AddTool(s, &mcp.Tool{Name: "patch_model_settings", Description: "Apply one previewed Bambu model or plate override to a new library 3MF, with required source hash, distinct filename and verified byte readback. Requires Library upload access.", Annotations: &mcp.ToolAnnotations{DestructiveHint: new(bool)}}, func(ctx context.Context, _ *mcp.CallToolRequest, in ModelPatchWrite) (*mcp.CallToolResult, Output, error) {
		data, err := c.DownloadLimited(ctx, in.ID, analysis.ArchiveLimit())
		if err != nil {
			return nil, Output{}, err
		}
		if in.SourceSHA != digest(data) {
			return nil, Output{}, fmt.Errorf("source hash differs; preview again")
		}
		_, edited, err := prepareModelPatch(data, in.ModelPatch)
		if err != nil {
			return nil, Output{}, err
		}
		sourceName, err := exportName(ctx, c, in.ID)
		if err != nil {
			return nil, Output{}, err
		}
		result, err := saveProjectCopy(ctx, c, in.ID, sourceName, in.Name, edited, in.FolderID)
		return nil, Output{result}, err
	})
}
