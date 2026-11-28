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
	ID      int            `json:"id" jsonschema:"Unsliced library 3MF ID"`
	Changes map[string]any `json:"changes" jsonschema:"Allowlisted global process settings with typed values. Infill uses percentage points; heights in mm."`
}

type ProjectWrite struct {
	ProjectChanges
	Name      string `json:"filename" jsonschema:"New distinct unsliced .3mf filename"`
	SourceSHA string `json:"expected_source_sha256" jsonschema:"Source SHA-256 returned by preview"`
}

func digest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

func prepareProjectChanges(data []byte, changes map[string]any) ([]analysis.SettingChange, []byte, error) {
	if len(changes) == 0 || len(changes) > 32 {
		return nil, nil, fmt.Errorf("provide 1–32 changes")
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
	cfg, err := analysis.ReadProjectConfig(p)
	if err != nil {
		return nil, nil, err
	}
	keys := make([]string, 0, len(changes))
	for key := range changes {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	plan := []analysis.SettingChange{}
	for _, key := range keys {
		raw, err := json.Marshal(changes[key])
		if err != nil {
			return nil, nil, fmt.Errorf("invalid value for %s: %w", key, err)
		}
		value, err := analysis.EncodeProcessSetting(key, raw)
		if err != nil {
			return nil, nil, err
		}
		if (key == "layer_height" || key == "initial_layer_print_height") && !analysis.LayerHeightCompatible(cfg, value) {
			return nil, nil, fmt.Errorf("%s cannot be verified against the embedded nozzle diameter", key)
		}
		updated, _ := json.Marshal(value)
		before := cfg[key]
		if before != nil {
			var scalar *string
			if json.Unmarshal(before, &scalar) != nil || scalar == nil {
				return nil, nil, fmt.Errorf("%s has a non-string embedded value; editing vectors or other representations is unsupported", key)
			}
		}
		if bytes.Equal(before, updated) {
			continue
		}
		plan = append(plan, analysis.SettingChange{Key: key, Before: before, After: updated})
		cfg[key] = updated
	}
	if len(plan) == 0 {
		return plan, nil, nil
	}
	if changes["sparse_infill_density"] != nil || changes["sparse_infill_pattern"] != nil {
		if err = validateSolidInfill(cfg); err != nil {
			return nil, nil, err
		}
	}
	if err = recordProcessOverrides(cfg, plan); err != nil {
		return nil, nil, err
	}
	encoded, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	updated, err := p.Replace(analysis.ProjectSettingsMember, encoded)
	return plan, updated, err
}

func saveProjectCopy(ctx context.Context, c *bambuddy.Client, sourceID int, sourceName, name string, edited []byte) (any, error) {
	if strings.EqualFold(sourceName, name) || len(name) > 200 || strings.TrimSpace(name) != name || !strings.HasSuffix(strings.ToLower(name), ".3mf") ||
		strings.HasSuffix(strings.ToLower(name), ".gcode.3mf") || strings.ContainsAny(name, "/\\:\x00\r\n") || len(name) <= 4 {
		return nil, fmt.Errorf("provide a distinct valid unsliced .3mf filename")
	}
	v, err := c.Upload(ctx, name, edited)
	if err != nil {
		return nil, fmt.Errorf("upload outcome unconfirmed; inspect the library before retrying: %w", err)
	}
	result, err := profileObject(v)
	if err != nil {
		return nil, fmt.Errorf("upload result invalid; inspect the library before retrying")
	}
	id, ok := result["id"].(float64)
	if !ok || id < 1 || id > 2147483647 || id != float64(int(id)) || int(id) == sourceID {
		return nil, fmt.Errorf("upload did not return a distinct valid result ID; inspect the library before retrying")
	}
	stored, err := c.DownloadLimited(ctx, int(id), analysis.MaxEditable3MF)
	if err != nil || !bytes.Equal(stored, edited) {
		return nil, fmt.Errorf("upload returned file %d but readback failed or differs; inspect that file before retrying", int(id))
	}
	actualName, err := exportName(ctx, c, int(id))
	if err != nil {
		return nil, fmt.Errorf("file %d bytes verified but metadata lookup failed: %w", int(id), err)
	}
	return map[string]any{"file_id": int(id), "filename": actualName, "source_id": sourceID, "sha256": digest(stored), "verified": true, "requires_slicing": true}, nil
}

func registerProjectSettings(s *mcp.Server, c *bambuddy.Client) {
	mcp.AddTool(s, &mcp.Tool{Name: "validate_3mf", Description: "Read and check managed 3MF ZIP structure, size, CRC and project-setting JSON. Reports slice artifacts. Validation does not run the slicer.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, func(ctx context.Context, _ *mcp.CallToolRequest, in ID) (*mcp.CallToolResult, Output, error) {
		b, err := c.DownloadLimited(ctx, in.ID, analysis.MaxEditable3MF)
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
	mcp.AddTool(s, &mcp.Tool{Name: "preview_3mf_changes", Description: "Read-only dry run for allowlisted global process settings on an unsliced library 3MF. Reports original/new values and source hash. Does not change profile assignments or hardware.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, func(ctx context.Context, _ *mcp.CallToolRequest, in ProjectChanges) (*mcp.CallToolResult, Output, error) {
		b, err := c.DownloadLimited(ctx, in.ID, analysis.MaxEditable3MF)
		if err != nil {
			return nil, Output{}, err
		}
		plan, _, err := prepareProjectChanges(b, in.Changes)
		if err != nil {
			return nil, Output{}, err
		}
		return nil, Output{map[string]any{"source_sha256": digest(b), "changes": plan, "requires_slicing": true}}, nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "patch_3mf_settings", Description: "Create a new library 3MF with previewed global process values and verify exact bytes by readback. Requires unchanged preview source hash and Library upload rights. Existing files are preserved.", Annotations: &mcp.ToolAnnotations{DestructiveHint: new(bool)}}, func(ctx context.Context, _ *mcp.CallToolRequest, in ProjectWrite) (*mcp.CallToolResult, Output, error) {
		b, err := c.DownloadLimited(ctx, in.ID, analysis.MaxEditable3MF)
		if err != nil {
			return nil, Output{}, err
		}
		if digest(b) != in.SourceSHA {
			return nil, Output{}, fmt.Errorf("source hash differs; preview again")
		}
		plan, edited, err := prepareProjectChanges(b, in.Changes)
		if err != nil {
			return nil, Output{}, err
		}
		if len(plan) == 0 {
			return nil, Output{}, fmt.Errorf("no changes")
		}
		sourceName, err := exportName(ctx, c, in.ID)
		if err != nil {
			return nil, Output{}, err
		}
		result, err := saveProjectCopy(ctx, c, in.ID, sourceName, in.Name, edited)
		return nil, Output{result}, err
	})
}

// The first entry is the process preset's escaped list. Keep every existing
// byte of that list and all other preset entries while appending simple keys.
func recordProcessOverrides(cfg map[string]json.RawMessage, changes []analysis.SettingChange) error {
	const key = "different_settings_to_system"
	var groups []json.RawMessage
	if raw, ok := cfg[key]; ok {
		if json.Unmarshal(raw, &groups) != nil || len(groups) < 1 {
			return fmt.Errorf("invalid process override metadata")
		}
	} else {
		var filaments []json.RawMessage
		if raw, ok := cfg["filament_settings_id"]; ok && json.Unmarshal(raw, &filaments) != nil {
			return fmt.Errorf("invalid embedded filament list")
		}
		groups = make([]json.RawMessage, len(filaments)+2)
		for i := range groups {
			groups[i] = json.RawMessage(`""`)
		}
	}
	var process *string
	if json.Unmarshal(groups[0], &process) != nil || process == nil {
		return fmt.Errorf("invalid escaped process override list")
	}
	existing, err := processOverrideKeys(*process)
	if err != nil {
		return err
	}
	value := *process
	for _, change := range changes {
		if existing[change.Key] {
			continue
		}
		if value != "" {
			value += ";"
		}
		value += change.Key
	}
	groups[0], _ = json.Marshal(value)
	cfg[key], err = json.Marshal(groups)
	return err
}

func processOverrideKeys(input string) (map[string]bool, error) {
	keys := map[string]bool{}
	for rest := input; ; {
		rest = strings.TrimLeft(rest, " \t")
		if rest == "" {
			return keys, nil
		}
		if rest[0] == '"' {
			var key strings.Builder
			closed := false
			for i := 1; i < len(rest); i++ {
				c := rest[i]
				if c == '"' {
					rest = strings.TrimLeft(rest[i+1:], " \t")
					closed = true
					break
				}
				if c == '\\' {
					i++
					if i == len(rest) {
						break
					}
					c = rest[i]
					if c == 'r' {
						c = '\r'
					} else if c == 'n' {
						c = '\n'
					}
				}
				key.WriteByte(c)
			}
			if !closed || (rest != "" && rest[0] != ';') {
				return nil, fmt.Errorf("invalid escaped process override list")
			}
			keys[key.String()] = true
			if rest == "" {
				return keys, nil
			}
			rest = rest[1:]
		} else {
			word, tail, more := strings.Cut(rest, ";")
			keys[word] = true
			if !more {
				return keys, nil
			}
			rest = tail
		}
	}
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
