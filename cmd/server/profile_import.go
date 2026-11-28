package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"reflect"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

const maxPresetFile = 512 << 10
const maxPresetExpanded = 4 << 20

type PresetArchive struct {
	Filename string `json:"filename" jsonschema:"Original .json or .zip filename"`
	Data     []byte `json:"data" jsonschema:"Base64-encoded original export, up to 512 KiB"`
}

type originalPreset struct {
	Name string
	JSON []byte
}

func parsePresetArchive(in PresetArchive) ([]originalPreset, error) {
	if len(in.Data) == 0 || len(in.Data) > maxPresetFile || path.Base(in.Filename) != in.Filename || strings.ContainsAny(in.Filename, "\\:\x00\r\n") {
		return nil, fmt.Errorf("invalid preset filename or size")
	}
	names := []originalPreset{}
	seen := map[string]bool{}
	add := func(data []byte) error {
		dec := json.NewDecoder(bytes.NewReader(data))
		first, err := dec.Token()
		if err != nil || first != json.Delim('{') {
			return fmt.Errorf("expected a JSON object")
		}
		values := map[string]json.RawMessage{}
		for dec.More() {
			key, err := dec.Token()
			if err != nil {
				return err
			}
			name := key.(string)
			if _, ok := values[name]; ok {
				return fmt.Errorf("duplicate profile parameter %q", name)
			}
			var value json.RawMessage
			if err = dec.Decode(&value); err != nil {
				return err
			}
			values[name] = value
		}
		if _, err = dec.Token(); err != nil {
			return err
		}
		if _, err = dec.Token(); err != io.EOF {
			return fmt.Errorf("unexpected trailing JSON")
		}
		var name, kind string
		if json.Unmarshal(values["name"], &name) != nil || strings.TrimSpace(name) != name || name == "" || len(name) > 255 || strings.ContainsAny(name, "\x00\r\n") ||
			json.Unmarshal(values["type"], &kind) != nil || kind != "filament" {
			return fmt.Errorf("expected a named filament preset")
		}
		key := strings.ToLower(name)
		if seen[key] {
			return fmt.Errorf("duplicate profile %q", name)
		}
		seen[key] = true
		names = append(names, originalPreset{name, data})
		return nil
	}
	switch strings.ToLower(path.Ext(in.Filename)) {
	case ".json":
		if err := add(in.Data); err != nil {
			return nil, err
		}
	case ".zip":
		z, err := zip.NewReader(bytes.NewReader(in.Data), int64(len(in.Data)))
		if err != nil {
			return nil, fmt.Errorf("invalid preset ZIP: %w", err)
		}
		if len(z.File) > 128 {
			return nil, fmt.Errorf("too many ZIP entries")
		}
		paths := map[string]bool{}
		var expanded int
		for _, f := range z.File {
			name := strings.TrimSuffix(f.Name, "/")
			key := strings.ToLower(name)
			if !validArchivePath(name) || paths[key] {
				return nil, fmt.Errorf("unsafe or duplicate ZIP path")
			}
			paths[key] = true
			if f.FileInfo().IsDir() && f.UncompressedSize64 == 0 {
				continue
			}
			if !f.Mode().IsRegular() || !strings.EqualFold(path.Ext(name), ".json") || f.UncompressedSize64 > maxPresetFile {
				return nil, fmt.Errorf("unsupported ZIP entry type or size")
			}
			r, err := f.Open()
			if err != nil {
				return nil, err
			}
			data, err := io.ReadAll(io.LimitReader(r, maxPresetFile+1))
			r.Close()
			expanded += len(data)
			if err != nil || len(data) > maxPresetFile || expanded > maxPresetExpanded {
				return nil, fmt.Errorf("invalid or oversized expanded ZIP")
			}
			if err = add(data); err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
		}
	default:
		return nil, fmt.Errorf("expected .json or .zip")
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("no filament profiles in export")
	}
	return names, nil
}

func validArchivePath(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.HasPrefix(name, "../") && !path.IsAbs(name) &&
		name == path.Clean(name) && !strings.ContainsAny(name, "\\:\x00\r\n")
}

func validatePresetArchive(ctx context.Context, c inventoryClient, in PresetArchive) (any, error) {
	names, err := parsePresetArchive(in)
	if err != nil {
		return nil, err
	}
	v, err := c.JSON(ctx, "GET", "/local-presets/", nil)
	if err != nil {
		return nil, err
	}
	groups, err := profileObject(v)
	if err != nil {
		return nil, err
	}
	conflicts := []string{}
	for _, group := range []string{"filament", "printer", "process"} {
		rows, err := profileRows(groups[group])
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			current, ok := row["name"].(string)
			if !ok {
				return nil, fmt.Errorf("invalid existing preset name")
			}
			for _, original := range names {
				if strings.EqualFold(current, original.Name) {
					conflicts = append(conflicts, original.Name)
				}
			}
		}
	}
	profileNames := make([]string, 0, len(names))
	for _, original := range names {
		profileNames = append(profileNames, original.Name)
	}
	return map[string]any{"profile_names": profileNames, "name_conflicts": conflicts, "valid": len(conflicts) == 0}, nil
}

type PresetReadback struct {
	ID      int           `json:"id" jsonschema:"Numeric local filament preset ID"`
	Archive PresetArchive `json:"archive" jsonschema:"Original JSON or ZIP containing the exact stored profile name"`
}

func verifyPresetImport(ctx context.Context, c *bambuddy.Client, in PresetReadback) (any, error) {
	if in.ID < 1 {
		return nil, fmt.Errorf("invalid local preset ID")
	}
	originals, err := parsePresetArchive(in.Archive)
	if err != nil {
		return nil, err
	}
	var stored struct {
		Name    string                     `json:"name"`
		Type    string                     `json:"preset_type"`
		Setting map[string]json.RawMessage `json:"setting"`
	}
	if err = c.DecodeJSON(ctx, "GET", fmt.Sprintf("/local-presets/%d", in.ID), nil, &stored); err != nil {
		return nil, err
	}
	if stored.Type != "filament" || stored.Setting == nil {
		return nil, fmt.Errorf("missing stored filament settings")
	}
	for _, original := range originals {
		if original.Name != stored.Name {
			continue
		}
		var fields map[string]json.RawMessage
		if err = json.Unmarshal(original.JSON, &fields); err != nil {
			return nil, err
		}
		changed, added := []string{}, []string{}
		for key, raw := range fields {
			value, ok := stored.Setting[key]
			if !ok || !sameJSONValue(raw, value) {
				changed = append(changed, key)
			}
		}
		for key := range stored.Setting {
			if _, ok := fields[key]; !ok {
				added = append(added, key)
			}
		}
		slices.Sort(changed)
		slices.Sort(added)
		return map[string]any{"id": in.ID, "name": stored.Name, "original_parameters_match": len(changed) == 0, "changed_or_missing": changed, "added": added}, nil
	}
	return nil, fmt.Errorf("stored name absent from original export")
}

func sameJSONValue(a, b json.RawMessage) bool {
	decode := func(raw json.RawMessage) (any, error) {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		var value any
		err := d.Decode(&value)
		return value, err
	}
	x, ex := decode(a)
	y, ey := decode(b)
	return ex == nil && ey == nil && reflect.DeepEqual(x, y)
}

func registerPresetImportValidation(s *mcp.Server, c *bambuddy.Client) {
	mcp.AddTool(s, &mcp.Tool{Name: "verify_filament_profile_import", Description: "Read back a local filament preset by numeric ID and compare every parameter with the exact named profile in the original base64 JSON or ZIP. Reports changed, missing and added fields. Requires local preset read access."}, func(ctx context.Context, _ *mcp.CallToolRequest, in PresetReadback) (*mcp.CallToolResult, Output, error) {
		v, err := verifyPresetImport(ctx, c, in)
		return nil, Output{v}, err
	})

	mcp.AddTool(s, &mcp.Tool{Name: "validate_filament_profile_import", Description: "Read-only preflight for original base64 JSON or ZIP filament exports up to 512 KiB. Checks archive safety, profile type, duplicate names and conflicts against BamBuddy local presets. Requires local preset read access. Reports conflicts and rejects malformed exports. Import requires the BamBuddy web UI."}, func(ctx context.Context, _ *mcp.CallToolRequest, in PresetArchive) (*mcp.CallToolResult, Output, error) {
		v, err := validatePresetArchive(ctx, c, in)
		return nil, Output{v}, err
	})
}
