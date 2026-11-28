package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type FilamentAttachment struct {
	File     OpenAIFile `json:"file" jsonschema:"ChatGPT-authorized original JSON or ZIP export no larger than 512 KiB"`
	VerifyID int        `json:"verify_local_preset_id,omitempty" jsonschema:"Optional known local preset ID to verify after manual import"`
}

func presetDependencies(originals []originalPreset, groups map[string]any) ([]map[string]any, error) {
	bundled := map[string]bool{}
	for _, p := range originals {
		bundled[p.Name] = true
	}
	installed, err := profileRows(groups["filament"])
	if err != nil {
		return nil, err
	}
	local := map[string]int{}
	for _, r := range installed {
		local[textField(r, "name")]++
	}
	details := make([]map[string]any, 0, len(originals))
	for _, p := range originals {
		cfg := struct {
			Inherits     string          `json:"inherits"`
			Compatible   json.RawMessage `json:"compatible_printers"`
			FilamentType json.RawMessage `json:"filament_type"`
		}{}
		if err = json.Unmarshal(p.JSON, &cfg); err != nil {
			return nil, fmt.Errorf("invalid filament profile dependency metadata for %q", p.Name)
		}
		state := "none"
		switch {
		case cfg.Inherits == p.Name:
			state = "self_reference"
		case cfg.Inherits == "": // No dependency declared.
		case bundled[cfg.Inherits] && local[cfg.Inherits] > 0:
			state = "archive_and_local_candidates"
		case bundled[cfg.Inherits]:
			state = "archive_candidate"
		case local[cfg.Inherits] == 1:
			state = "local_candidate"
		case local[cfg.Inherits] > 1:
			state = "ambiguous_local_candidates"
		default:
			state = "unverified_base"
		}
		details = append(details, map[string]any{"name": p.Name, "inherits": cfg.Inherits, "parent_evidence": state, "declared_compatible_printers": cfg.Compatible, "declared_filament_type": cfg.FilamentType})
	}
	return details, nil
}

func registerFilamentAttachment(s *mcp.Server, c *bambuddy.Client) {
	addFilamentAttachmentTool(s, c, downloadChatFileLimited)
}

func addFilamentAttachmentTool(s *mcp.Server, c *bambuddy.Client, download func(context.Context, string, int64) ([]byte, error)) {
	mcp.AddTool(s, &mcp.Tool{Name: "preview_filament_profile_attachment", Description: "Validate an authorized ChatGPT JSON or ZIP filament attachment (up to 512 KiB), report profile names, inheritance candidates and conflicts, or verify a numeric local preset against the same original after manual import. Requires local preset read access. No BamBuddy writes.", Meta: mcp.Meta{"openai/fileParams": []string{"file"}}, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, func(ctx context.Context, _ *mcp.CallToolRequest, in FilamentAttachment) (*mcp.CallToolResult, Output, error) {
		name := in.File.FileName
		lower := strings.ToLower(name)
		if in.VerifyID < 0 || in.File.FileID == "" || !allowedFileURL(in.File.DownloadURL) || !validArchivePath(name) || strings.Contains(name, "/") || (!strings.HasSuffix(lower, ".json") && !strings.HasSuffix(lower, ".zip")) {
			return nil, Output{}, fmt.Errorf("valid original JSON or ZIP attachment and optional positive preset ID required")
		}
		data, err := download(ctx, in.File.DownloadURL, maxPresetFile)
		if err != nil {
			return nil, Output{}, err
		}
		archive := PresetArchive{Filename: name, Data: data}
		if in.VerifyID > 0 {
			v, err := verifyPresetImport(ctx, c, PresetReadback{ID: in.VerifyID, Archive: archive})
			return nil, Output{v}, err
		}
		v, err := validatePresetArchive(ctx, c, archive)
		return nil, Output{v}, err
	})
}
