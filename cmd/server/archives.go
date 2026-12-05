package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"image/png"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

// Archive routes follow BamBuddy 1.3.2 backend/app/api/routes/archives.py.
// All of them use archive read own/all permissions and the printer scope of
// the configured API key. Archive IDs, library file IDs and slice job IDs are
// separate namespaces.

type ArchiveListInput struct {
	Query     string `json:"query,omitempty" jsonschema:"Full-text search over print name, filename, tags, notes, designer and filament type (at least 2 characters)"`
	PrinterID int    `json:"printer_id,omitempty" jsonschema:"Exact printer ID"`
	ProjectID int    `json:"project_id,omitempty" jsonschema:"Exact native project ID"`
	DateFrom  string `json:"date_from,omitempty" jsonschema:"YYYY-MM-DD, first archive creation day (not with query)"`
	DateTo    string `json:"date_to,omitempty" jsonschema:"YYYY-MM-DD, last archive creation day (not with query)"`
	Status    string `json:"status,omitempty" jsonschema:"Latest run status such as completed, failed, cancelled or printing"`
	Material  string `json:"material,omitempty" jsonschema:"Case-insensitive filament type contained in the archive, e.g. PETG"`
	Sort      string `json:"sort,omitempty" jsonschema:"newest (default), oldest, name, print_time or filament_grams; applied to the returned page"`
	Limit     int    `json:"limit,omitempty" jsonschema:"1-100, default 25"`
	Offset    int    `json:"offset,omitempty" jsonschema:"Zero-based upstream offset"`
}

type ArchiveID struct {
	ArchiveID int `json:"archive_id" jsonschema:"Exact BamBuddy print archive ID (not a library file or slice job ID)"`
}

type ArchiveImageInput struct {
	ArchiveID int    `json:"archive_id" jsonschema:"Exact BamBuddy print archive ID"`
	Kind      string `json:"kind" jsonschema:"thumbnail, plate or photo"`
	Plate     int    `json:"plate,omitempty" jsonschema:"One-based plate index for kind=plate"`
	Filename  string `json:"filename,omitempty" jsonschema:"Exact photo filename from get_archive for kind=photo"`
}

type archiveRecord map[string]json.RawMessage

func (a archiveRecord) str(key string) string {
	var s string
	json.Unmarshal(a[key], &s)
	return s
}

func (a archiveRecord) num(key string) (float64, bool) {
	var n *float64
	if json.Unmarshal(a[key], &n) != nil || n == nil {
		return 0, false
	}
	return *n, true
}

func archivePath(id int) string { return fmt.Sprintf("/archives/%d", id) }

func readArchive(ctx context.Context, c *bambuddy.Client, id int) (archiveRecord, error) {
	if id < 1 {
		return nil, fmt.Errorf("positive archive_id required")
	}
	var a archiveRecord
	if err := c.DecodeJSON(ctx, "GET", archivePath(id), nil, &a); err != nil {
		return nil, err
	}
	var got int
	if json.Unmarshal(a["id"], &got) != nil {
		return nil, fmt.Errorf("archive %d readback has no identity", id)
	}
	if got != id {
		return nil, fmt.Errorf("archive %d was merged into archive %d; use the exact archive ID %d", id, got, got)
	}
	return a, nil
}

var archiveSummaryKeys = []string{"id", "print_name", "filename", "printer_id", "project_id", "project_name", "status", "plate_id",
	"created_at", "started_at", "completed_at", "print_time_seconds", "actual_time_seconds", "filament_used_grams", "filament_type",
	"filament_color", "layer_height", "nozzle_diameter", "sliced_for_model", "run_count", "latest_run_id", "object_count",
	"content_hash", "file_size", "is_favorite", "tags"}

func summarizeArchive(a archiveRecord) map[string]any {
	out := map[string]any{}
	for _, key := range archiveSummaryKeys {
		var v any
		json.Unmarshal(a[key], &v)
		out[key] = v
	}
	out["has_source_3mf"] = a.str("source_3mf_path") != ""
	return out
}

func validDay(s string) bool {
	_, err := time.Parse("2006-01-02", s)
	return err == nil
}

func listArchives(ctx context.Context, c *bambuddy.Client, in ArchiveListInput) (any, error) {
	if in.Limit == 0 {
		in.Limit = 25
	}
	if in.Limit < 1 || in.Limit > 100 || in.Offset < 0 || in.Offset > 100000 || in.PrinterID < 0 || in.ProjectID < 0 {
		return nil, fmt.Errorf("invalid limit, offset or ID filter")
	}
	q := url.Values{"limit": {strconv.Itoa(in.Limit)}, "offset": {strconv.Itoa(in.Offset)}}
	upstream, local := []string{}, []string{}
	if in.PrinterID > 0 {
		q.Set("printer_id", strconv.Itoa(in.PrinterID))
		upstream = append(upstream, "printer_id")
	}
	if in.ProjectID > 0 {
		q.Set("project_id", strconv.Itoa(in.ProjectID))
		upstream = append(upstream, "project_id")
	}
	path := "/archives/"
	query := strings.TrimSpace(in.Query)
	if query != "" {
		if len([]rune(query)) < 2 || len(query) > 200 {
			return nil, fmt.Errorf("query needs 2-200 characters")
		}
		if in.DateFrom != "" || in.DateTo != "" {
			return nil, fmt.Errorf("BamBuddy archive search has no date filter; omit query or the dates")
		}
		path = "/archives/search"
		q.Set("q", query)
		upstream = append(upstream, "query")
		if in.Status != "" {
			q.Set("status", in.Status)
			upstream = append(upstream, "status")
		}
	} else {
		for _, d := range []struct{ key, value string }{{"date_from", in.DateFrom}, {"date_to", in.DateTo}} {
			if d.value == "" {
				continue
			}
			if !validDay(d.value) {
				return nil, fmt.Errorf("%s must be YYYY-MM-DD", d.key)
			}
			q.Set(d.key, d.value)
			upstream = append(upstream, d.key)
		}
		if in.Status != "" {
			local = append(local, "status")
		}
	}
	if in.Material != "" {
		local = append(local, "material")
	}
	var rows []archiveRecord
	if err := c.DecodeJSON(ctx, "GET", path+"?"+q.Encode(), nil, &rows); err != nil {
		return nil, err
	}
	if rows == nil {
		return nil, fmt.Errorf("unexpected archive list response")
	}
	upstreamCount := len(rows)
	filtered := rows[:0]
	for _, a := range rows {
		if query == "" && in.Status != "" && !strings.EqualFold(a.str("status"), in.Status) {
			continue
		}
		if in.Material != "" && !strings.Contains(strings.ToLower(a.str("filament_type")), strings.ToLower(in.Material)) {
			continue
		}
		filtered = append(filtered, a)
	}
	order := map[string]func(a, b archiveRecord) int{
		"newest": func(a, b archiveRecord) int { return strings.Compare(b.str("created_at"), a.str("created_at")) },
		"oldest": func(a, b archiveRecord) int { return strings.Compare(a.str("created_at"), b.str("created_at")) },
		"name": func(a, b archiveRecord) int {
			return strings.Compare(strings.ToLower(a.str("print_name")), strings.ToLower(b.str("print_name")))
		},
		"print_time": func(a, b archiveRecord) int {
			x, _ := a.num("print_time_seconds")
			y, _ := b.num("print_time_seconds")
			return int(y - x)
		},
		"filament_grams": func(a, b archiveRecord) int {
			x, _ := a.num("filament_used_grams")
			y, _ := b.num("filament_used_grams")
			switch {
			case x > y:
				return -1
			case x < y:
				return 1
			}
			return 0
		},
	}
	sortKey := in.Sort
	if sortKey == "" {
		sortKey = "newest"
		if query != "" {
			sortKey = "relevance"
		}
	}
	if sortKey != "relevance" {
		cmp, ok := order[sortKey]
		if !ok {
			return nil, fmt.Errorf("sort must be newest, oldest, name, print_time or filament_grams")
		}
		slices.SortStableFunc(filtered, cmp)
	}
	items := make([]map[string]any, 0, len(filtered))
	for _, a := range filtered {
		items = append(items, summarizeArchive(a))
	}
	var next any
	if upstreamCount == in.Limit {
		next = in.Offset + in.Limit
	}
	return map[string]any{"items": items, "returned": len(items), "upstream_page_size": upstreamCount, "offset": in.Offset, "limit": in.Limit,
		"next_offset": next, "sort": sortKey, "upstream_filters": upstream, "page_filters": local,
		"note": "Page filters and sorting apply to the upstream page only; continue with next_offset for further results. IDs are archive IDs."}, nil
}

func notAvailable(reason string) map[string]any {
	return map[string]any{"available": false, "reason": reason}
}

func rawValue(a archiveRecord, key string) any {
	raw, ok := a[key]
	if !ok {
		return notAvailable("not provided by BamBuddy")
	}
	var v any
	json.Unmarshal(raw, &v)
	if v == nil {
		return notAvailable("not recorded")
	}
	return v
}

// libraryMatches looks for library files with the archive's SHA-256. The
// BamBuddy library list omits hashes, so candidates are read individually.
func libraryMatches(ctx context.Context, c *bambuddy.Client, a archiveRecord, id int) map[string]any {
	hash := a.str("content_hash")
	result := map[string]any{"method": "exact SHA-256 equality of library file_hash and archive content_hash", "matches": []any{}, "candidates_checked": 0}
	if hash == "" {
		result["state"] = "unknown: archive has no content hash"
		return result
	}
	candidates := map[int]bool{}
	addRows := func(path string) {
		var rows []libraryFile
		if c.DecodeJSON(ctx, "GET", path, nil, &rows) == nil {
			for _, f := range rows {
				if f.ID > 0 && len(candidates) < 200 {
					candidates[f.ID] = true
				}
			}
		}
	}
	var linked []libraryFolder
	if c.DecodeJSON(ctx, "GET", fmt.Sprintf("/library/folders/by-archive/%d", id), nil, &linked) == nil {
		for _, f := range linked {
			addRows(fmt.Sprintf("/library/files?folder_id=%d&include_root=false&recursive=true", f.ID))
		}
	}
	var project int
	if json.Unmarshal(a["project_id"], &project) == nil && project > 0 {
		addRows(fmt.Sprintf("/library/files?project_id=%d", project))
	}
	stem := strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(a.str("filename")), ".3mf"), ".gcode")
	if all, err := allLibraryFiles(ctx, c, FolderFilter{}); err == nil {
		rows, _ := all.([]any)
		for _, raw := range rows {
			m, _ := raw.(map[string]any)
			name, _ := m["filename"].(string)
			n, _ := m["id"].(float64)
			base := strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(name), ".3mf"), ".gcode")
			if stem != "" && base == stem && len(candidates) < 200 {
				candidates[int(n)] = true
			}
		}
	}
	ids := make([]int, 0, len(candidates))
	for id := range candidates {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	matches := []any{}
	for _, fileID := range ids {
		f, err := readLibraryFile(ctx, c, fileID)
		if err == nil && strings.EqualFold(f.Hash, hash) {
			var folder any
			json.Unmarshal(f.Folder, &folder)
			matches = append(matches, map[string]any{"library_file_id": f.ID, "filename": f.Filename, "folder_id": folder, "size": f.Size})
		}
	}
	result["matches"], result["candidates_checked"] = matches, len(ids)
	result["state"] = "verified"
	if len(matches) == 0 {
		result["state"] = "no_identical_library_file_found"
	}
	return result
}

func getArchive(ctx context.Context, c *bambuddy.Client, id int) (any, error) {
	a, err := readArchive(ctx, c, id)
	if err != nil {
		return nil, err
	}
	var extra map[string]any
	json.Unmarshal(a["extra_data"], &extra)
	planned := map[string]any{"source": "values parsed by BamBuddy from the archived 3MF (slicer plan)"}
	for _, key := range []string{"print_time_seconds", "time_estimate_seconds", "filament_used_grams", "filament_type", "filament_color",
		"layer_height", "total_layers", "nozzle_diameter", "nozzle_temperature", "bed_temperature", "bed_type", "sliced_for_model"} {
		planned[key] = rawValue(a, key)
	}
	// BamBuddy mixes scopes on the archive record: per-print fields describe
	// the latest run, energy fields the first run and total_* all runs.
	recorded := map[string]any{"source": "values BamBuddy recorded during printing; see get_archive_print_runs for every individual run",
		"latest_run": map[string]any{"run_id": rawValue(a, "latest_run_id"), "actual_time_seconds": rawValue(a, "actual_time_seconds"),
			"time_accuracy": rawValue(a, "time_accuracy"), "started_at": rawValue(a, "started_at"), "completed_at": rawValue(a, "completed_at"),
			"status": rawValue(a, "status"), "failure_reason": rawValue(a, "failure_reason"), "user_verdict": rawValue(a, "user_verdict")},
		"first_run": map[string]any{"energy_kwh": rawValue(a, "energy_kwh"), "energy_cost": rawValue(a, "energy_cost"), "wear_cost": rawValue(a, "wear_cost")},
		"all_runs_aggregate": map[string]any{"run_count": rawValue(a, "run_count"), "total_filament_actual_grams": rawValue(a, "total_filament_actual_grams"),
			"total_energy_kwh": rawValue(a, "total_energy_kwh"), "total_energy_cost": rawValue(a, "total_energy_cost"), "total_cost": rawValue(a, "total_cost")},
		"temperatures": notAvailable("BamBuddy 1.3.2 archives do not record measured nozzle or bed temperatures or manual changes during a print"),
	}
	out := map[string]any{"archive_id": id, "identity": map[string]any{"filename": rawValue(a, "filename"), "print_name": rawValue(a, "print_name"),
		"file_size": rawValue(a, "file_size"), "content_hash_sha256": rawValue(a, "content_hash"), "created_at": rawValue(a, "created_at")},
		"printer_id": rawValue(a, "printer_id"), "plate_id": rawValue(a, "plate_id"), "project": map[string]any{"project_id": rawValue(a, "project_id"), "project_name": rawValue(a, "project_name")},
		"planned_slicer_values": planned, "recorded_print_values": recorded,
		"runs": map[string]any{"run_count": rawValue(a, "run_count"), "successful_run_count": rawValue(a, "successful_run_count"),
			"failed_run_count": rawValue(a, "failed_run_count"), "latest_run_id": rawValue(a, "latest_run_id"), "last_run_at": rawValue(a, "last_run_at")},
		"notes": rawValue(a, "notes"), "tags": rawValue(a, "tags"), "is_favorite": rawValue(a, "is_favorite"), "quantity": rawValue(a, "quantity"),
		"rating":     notAvailable("BamBuddy has no numeric rating; user_verdict (good/reject) and is_favorite are the recorded judgements"),
		"cost":       map[string]any{"file_cost": rawValue(a, "cost"), "all_runs_total_cost": rawValue(a, "total_cost")},
		"makerworld": map[string]any{"url": rawValue(a, "makerworld_url"), "designer": rawValue(a, "designer"), "external_url": rawValue(a, "external_url")},
		"media": map[string]any{"thumbnail": a.str("thumbnail_path") != "", "photos": rawValue(a, "photos"), "timelapse": a.str("timelapse_path") != "",
			"image_tool": "get_archive_image"},
		"source_3mf":       map[string]any{"attached": a.str("source_3mf_path") != "", "inspect": "inspect_archive_3mf with source_type archive_source"},
		"duplicates":       rawValue(a, "duplicates"),
		"extra_data":       extra,
		"id_namespaces":    "archive_id identifies this print archive; library_file_id values below are library files; slice job IDs are separate",
		"library_files":    libraryMatches(ctx, c, a, id),
		"archived_3mf":     "inspect_archive_3mf with source_type archive reads settings, objects, plates and the slice report",
		"unavailable_note": "Fields marked available=false are not recorded by BamBuddy for this archive.",
	}
	var plates any
	if err := c.DecodeJSON(ctx, "GET", archivePath(id)+"/plates", nil, &plates); err == nil {
		out["plates"] = plates
	} else {
		out["plates"] = notAvailable(err.Error())
	}
	var filaments any
	if err := c.DecodeJSON(ctx, "GET", archivePath(id)+"/filament-requirements", nil, &filaments); err == nil {
		out["filament_requirements"] = filaments
	} else {
		out["filament_requirements"] = notAvailable(err.Error())
	}
	return out, nil
}

func archiveRuns(ctx context.Context, c *bambuddy.Client, id int) (any, error) {
	if _, err := readArchive(ctx, c, id); err != nil {
		return nil, err
	}
	var runs struct {
		Items []map[string]any `json:"items"`
		Total int              `json:"total"`
	}
	if err := c.DecodeJSON(ctx, "GET", archivePath(id)+"/runs", nil, &runs); err != nil {
		return nil, err
	}
	if runs.Items == nil || runs.Total != len(runs.Items) {
		return nil, fmt.Errorf("unexpected archive runs response")
	}
	for _, run := range runs.Items {
		if archive, ok := run["archive_id"].(float64); ok && int(archive) != id {
			return nil, fmt.Errorf("run %v belongs to archive %v", run["id"], archive)
		}
	}
	return map[string]any{"archive_id": id, "total": runs.Total, "runs": runs.Items, "order": "newest first",
		"evidence": "duration_seconds, filament_used_grams and status are recorded per run; estimate_seconds and estimate_grams are slicer plans for the printed plate. Measured temperatures are not recorded."}, nil
}

func archiveImage(ctx context.Context, c *bambuddy.Client, in ArchiveImageInput) (*mcp.CallToolResult, PreviewData, error) {
	a, err := readArchive(ctx, c, in.ArchiveID)
	if err != nil {
		return nil, PreviewData{}, err
	}
	var path string
	switch in.Kind {
	case "thumbnail":
		path = archivePath(in.ArchiveID) + "/thumbnail"
	case "plate":
		if in.Plate < 1 || in.Plate > 256 {
			return nil, PreviewData{}, fmt.Errorf("one-based plate required")
		}
		path = fmt.Sprintf("%s/plate-thumbnail/%d", archivePath(in.ArchiveID), in.Plate)
	case "photo":
		var photos []string
		json.Unmarshal(a["photos"], &photos)
		if in.Filename == "" || !slices.Contains(photos, in.Filename) || strings.ContainsAny(in.Filename, "/\\") {
			return nil, PreviewData{}, fmt.Errorf("photo filename must be one listed by get_archive")
		}
		path = archivePath(in.ArchiveID) + "/photos/" + url.PathEscape(in.Filename)
	default:
		return nil, PreviewData{}, fmt.Errorf("kind must be thumbnail, plate or photo")
	}
	b, err := c.Bytes(ctx, path, 4<<20)
	if err != nil {
		return nil, PreviewData{}, err
	}
	mime := "image/png"
	cfgW, cfgH := 0, 0
	if cfg, err := png.DecodeConfig(bytes.NewReader(b)); err == nil {
		cfgW, cfgH = cfg.Width, cfg.Height
	} else if cfg, err := jpeg.DecodeConfig(bytes.NewReader(b)); err == nil {
		mime, cfgW, cfgH = "image/jpeg", cfg.Width, cfg.Height
	} else {
		return nil, PreviewData{}, fmt.Errorf("archive image is neither PNG nor JPEG")
	}
	if cfgW < 1 || cfgH < 1 || cfgW > 8192 || cfgH > 8192 {
		return nil, PreviewData{}, fmt.Errorf("invalid image dimensions")
	}
	v := PreviewData{MIMEType: mime, Base64: base64.StdEncoding.EncodeToString(b), Width: cfgW, Height: cfgH}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.ImageContent{Data: b, MIMEType: mime}}}, v, nil
}

// SourceRef selects a 3MF by explicit namespace.
type SourceRef struct {
	SourceType string `json:"source_type" jsonschema:"library (library file ID), archive (print archive 3MF by archive ID) or archive_source (source project attached to an archive)"`
	SourceID   int    `json:"source_id" jsonschema:"Exact ID in the namespace given by source_type"`
}

type loadedSource struct {
	Type     string `json:"source_type"`
	ID       int    `json:"source_id"`
	Filename string `json:"filename"`
	Size     int    `json:"size"`
	SHA256   string `json:"sha256"`
	Archive  any    `json:"archive_hash_check,omitempty"`
}

func loadSource(ctx context.Context, c *bambuddy.Client, ref SourceRef) ([]byte, loadedSource, error) {
	meta := loadedSource{Type: ref.SourceType, ID: ref.SourceID}
	if ref.SourceID < 1 {
		return nil, meta, fmt.Errorf("positive source_id required")
	}
	var data []byte
	var err error
	switch ref.SourceType {
	case "library":
		var f libraryFile
		if f, err = readLibraryFile(ctx, c, ref.SourceID); err != nil {
			return nil, meta, err
		}
		meta.Filename = f.Filename
		data, err = c.DownloadLimited(ctx, ref.SourceID, analysis.ArchiveLimit())
	case "archive", "archive_source":
		var a archiveRecord
		if a, err = readArchive(ctx, c, ref.SourceID); err != nil {
			return nil, meta, err
		}
		meta.Filename = a.str("filename")
		suffix := "/download"
		if ref.SourceType == "archive_source" {
			if a.str("source_3mf_path") == "" {
				return nil, meta, fmt.Errorf("archive %d has no attached source 3MF", ref.SourceID)
			}
			suffix = "/source"
			meta.Filename = pathBase(a.str("source_3mf_path"))
		}
		data, err = c.Bytes(ctx, archivePath(ref.SourceID)+suffix, analysis.ArchiveLimit())
		if err == nil && ref.SourceType == "archive" {
			if hash := a.str("content_hash"); hash != "" {
				meta.Archive = map[string]any{"content_hash": hash, "matches_download": strings.EqualFold(hash, digest(data))}
				if !strings.EqualFold(hash, digest(data)) {
					return nil, meta, fmt.Errorf("archive %d download does not match its recorded content hash", ref.SourceID)
				}
			}
		}
	default:
		return nil, meta, fmt.Errorf("source_type must be library, archive or archive_source")
	}
	if err != nil {
		var status *bambuddy.HTTPError
		if errors.As(err, &status) && status.Status == 404 {
			return nil, meta, fmt.Errorf("%s %d has no downloadable 3MF: %w", ref.SourceType, ref.SourceID, err)
		}
		return nil, meta, err
	}
	meta.Size, meta.SHA256 = len(data), digest(data)
	return data, meta, nil
}

func pathBase(p string) string {
	if i := strings.LastIndexAny(p, "/\\"); i >= 0 {
		return p[i+1:]
	}
	return p
}

func registerArchives(s *mcp.Server, c *bambuddy.Client) {
	ro := &mcp.ToolAnnotations{ReadOnlyHint: true}
	mcp.AddTool(s, &mcp.Tool{Name: "list_archives", Annotations: ro, Description: "List or search BamBuddy print archives (already printed jobs) with stable archive IDs. Supports text search, printer, project, date range, status and material filters, sorting and offset pagination. Use get_archive for details."}, func(ctx context.Context, _ *mcp.CallToolRequest, in ArchiveListInput) (*mcp.CallToolResult, Output, error) {
		v, err := listArchives(ctx, c, in)
		return nil, Output{v}, err
	})
	mcp.AddTool(s, &mcp.Tool{Name: "get_archive", Annotations: ro, Description: "Read everything BamBuddy records for one print archive ID: file, printer, dates, status, durations, filament, plates, project, notes, verdict, photos, and library files with an identical SHA-256. Separates planned slicer values from recorded print values and marks missing data as unavailable."}, func(ctx context.Context, _ *mcp.CallToolRequest, in ArchiveID) (*mcp.CallToolResult, Output, error) {
		v, err := getArchive(ctx, c, in.ArchiveID)
		return nil, Output{v}, err
	})
	mcp.AddTool(s, &mcp.Tool{Name: "get_archive_print_runs", Annotations: ro, Description: "Read every recorded print run of one archive ID (status, start/end, duration, filament, printer, notes, photos, slicer estimate). Read-only history."}, func(ctx context.Context, _ *mcp.CallToolRequest, in ArchiveID) (*mcp.CallToolResult, Output, error) {
		v, err := archiveRuns(ctx, c, in.ArchiveID)
		return nil, Output{v}, err
	})
	mcp.AddTool(s, &mcp.Tool{Name: "get_archive_image", Annotations: ro, Description: "Return an archive thumbnail, a slicer plate thumbnail or a finish photo as MCP image content."}, func(ctx context.Context, _ *mcp.CallToolRequest, in ArchiveImageInput) (*mcp.CallToolResult, PreviewData, error) {
		return archiveImage(ctx, c, in)
	})
	mcp.AddTool(s, &mcp.Tool{Name: "inspect_archive_3mf", Annotations: ro, Description: "Analyze a 3MF from a print archive, an archive's attached source project, or a library file (explicit source_type). Reports package state, printer/process/filament profiles, global settings, object/part/modifier overrides, plates, instance positions and transforms, geometry, support and filament assignments, slice report, previews and optional layer statistics."}, func(ctx context.Context, _ *mcp.CallToolRequest, in InspectSourceInput) (*mcp.CallToolResult, Output, error) {
		v, err := inspectSource(ctx, c, in)
		return nil, Output{v}, err
	})
}
