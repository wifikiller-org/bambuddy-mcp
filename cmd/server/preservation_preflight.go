package main

import (
	"context"
	"fmt"
	"os"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

func configuredProfileProvider(ctx context.Context) (analysis.ProfileProvider, error) {
	directory := os.Getenv("MCP_PROFILE_BUNDLE_DIR")
	version := os.Getenv("MCP_PROFILE_SLICER_VERSION")
	digest := os.Getenv("MCP_PROFILE_BUNDLE_SHA256")
	provenance := os.Getenv("MCP_PROFILE_PROVENANCE")
	vendor := os.Getenv("MCP_PROFILE_VENDOR")
	if directory == "" && version == "" && digest == "" && provenance == "" && vendor == "" {
		return nil, nil
	}
	if directory == "" || version == "" || digest == "" || provenance == "" {
		return nil, fmt.Errorf("MCP_PROFILE_BUNDLE_DIR, MCP_PROFILE_SLICER_VERSION, MCP_PROFILE_BUNDLE_SHA256 and MCP_PROFILE_PROVENANCE must all be configured")
	}
	if vendor == "" {
		vendor = "BBL"
	}
	return analysis.LoadLocalProfileBundle(ctx, directory, vendor, version, digest, provenance)
}

// This only gathers evidence; it must not submit or upload anything until
// transformation, a complete diff and result verification are implemented.
func preservationPreflight(ctx context.Context, c *bambuddy.Client, provider analysis.ProfileProvider, in Slice) (*mcp.CallToolResult, Output, error) {
	blocked := func(message string, evidence map[string]any) (*mcp.CallToolResult, Output, error) {
		evidence["status"] = "blocked"
		evidence["error"] = message
		evidence["job_submitted"] = false
		return structuredToolResult(&mcp.CallToolResult{IsError: true}, evidence)
	}
	evidence := map[string]any{}
	if in.Process != nil {
		return blocked("process must be omitted when preserving the original process settings; no slice was submitted", evidence)
	}
	if provider == nil {
		return blocked("preservation unavailable: configure a verified local profile bundle; no slice was submitted", evidence)
	}
	evidence["profile_bundle"] = provider.Identity()
	if provider.Identity().Integrity != "verified_against_configured_digest" {
		return blocked("profile bundle digest is not verified against configured expectations", evidence)
	}
	if in.ID < 1 || in.Plate < 0 || !validPreset(in.Printer) || in.Printer.Source != "standard" || (in.Resolution == nil && len(in.Filaments) == 0) || (in.Resolution != nil && len(in.Filaments) != 0) || len(in.Filaments) > 32 {
		return blocked("preservation requires a source, standard machine profile and ordered filament references or spool resolution", evidence)
	}
	machine, err := analysis.ResolveProvidedProfile(ctx, provider, "machine", in.Printer.ID)
	if err != nil {
		return blocked("cannot resolve machine profile: "+err.Error(), evidence)
	}
	evidence["machine_profile"] = map[string]any{"name": machine.Name, "inheritance_chain": machine.Chain}
	filaments := in.Filaments
	if in.Resolution != nil {
		resolved, err := resolveSpools(ctx, c, *in.Resolution, in.Printer)
		if err != nil {
			return blocked("cannot resolve inventory spools: "+err.Error(), evidence)
		}
		evidence["resolved_spools"] = resolved
		for _, r := range resolved {
			filaments = append(filaments, r.Reference)
		}
	}
	profiles := make([]map[string]any, 0, len(filaments))
	for _, ref := range filaments {
		if !validPreset(ref) || ref.Source != "standard" {
			return blocked("local filament profile resolution is not supported by this preflight", evidence)
		}
		filament, err := analysis.ResolveProvidedProfile(ctx, provider, "filament", ref.ID)
		if err != nil {
			return blocked("cannot resolve filament profile: "+err.Error(), evidence)
		}
		profiles = append(profiles, map[string]any{"name": filament.Name, "inheritance_chain": filament.Chain})
	}
	evidence["filament_profiles"] = profiles
	data, err := c.Download(ctx, in.ID)
	if err != nil {
		return blocked("cannot inspect source project: "+err.Error(), evidence)
	}
	expectation, err := analysis.PrepareSlice(data, in.Plate)
	if err != nil {
		return blocked("cannot inspect source project layout: "+err.Error(), evidence)
	}
	evidence["source"] = map[string]any{"id": in.ID, "sha256": digest(data), "requested_plate": in.Plate}
	evidence["source_layout"] = map[string]any{"bambu_layout": expectation.BambuLayout, "state": "read"}
	evidence["unresolved"] = []string{"target compatibility and geometry", "complete configuration diff and approval", "temporary project transformation", "post-slice verification"}
	return blocked("preservation preflight is incomplete; no project was uploaded and no slice was submitted", evidence)
}
