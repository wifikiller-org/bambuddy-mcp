package printerstorage

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxEntries     = 2000
	maxDirectories = 32
)

type ListOptions struct {
	PrinterID  int    `json:"printer_id" jsonschema:"Exact positive BamBuddy printer ID; never a library or archive ID"`
	Directory  string `json:"directory,omitempty" jsonschema:"Absolute canonical printer path; defaults to /; no dot segments, percent escapes or backslashes"`
	FileType   string `json:"file_type,omitempty" jsonschema:"Optional extension filter: gcode, gcode.3mf, 3mf, mp4, avi, log, bin or tmp"`
	Offset     int    `json:"offset,omitempty" jsonschema:"Zero-based result offset; 0 through 2000; pagination is local to this bounded scan"`
	Limit      int    `json:"limit,omitempty" jsonschema:"Page size 1 through 200; omitted or zero defaults to 100"`
	SortBy     string `json:"sort_by,omitempty" jsonschema:"name (default), size or modified; timestamps are best-effort, not retention evidence"`
	Descending bool   `json:"descending,omitempty" jsonschema:"Reverse primary sort; path remains the stable tie breaker"`
	Recursive  bool   `json:"recursive,omitempty" jsonschema:"Inspect discovered subdirectories within strict scan limits; never follow caller-supplied file links"`
	MaxDepth   int    `json:"max_depth,omitempty" jsonschema:"0 through 3; recursive default is 1; zero lists the selected directory only when recursive is false"`
}

func validPath(p string) bool {
	if p == "" || !utf8.ValidString(p) || len(p) > 1024 || !strings.HasPrefix(p, "/") || path.Clean(p) != p || strings.ContainsAny(p, "\\%") {
		return false
	}
	for _, r := range p {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func (o ListOptions) normalized() (ListOptions, error) {
	if o.Directory == "" {
		o.Directory = "/"
	}
	if o.Limit == 0 {
		o.Limit = 100
	}
	if o.SortBy == "" {
		o.SortBy = "name"
	}
	if o.Recursive && o.MaxDepth == 0 {
		o.MaxDepth = 1
	}
	if o.PrinterID < 1 || o.PrinterID > 2147483647 || !validPath(o.Directory) || o.Limit < 1 || o.Limit > 200 ||
		o.Offset < 0 || o.Offset > maxEntries || o.MaxDepth < 0 || o.MaxDepth > 3 || (!o.Recursive && o.MaxDepth != 0) ||
		!slices.Contains([]string{"name", "size", "modified"}, o.SortBy) ||
		!slices.Contains([]string{"", "gcode", "gcode.3mf", "3mf", "mp4", "avi", "log", "bin", "tmp"}, o.FileType) {
		return o, &Error{Code: "invalid_list_parameters"}
	}
	return o, nil
}

type File struct {
	Name                 string   `json:"name"`
	Path                 string   `json:"path"`
	SizeBytes            *int64   `json:"size_bytes"`
	ModifiedAt           *string  `json:"modified_at"`
	IsDirectory          bool     `json:"is_directory"`
	Category             string   `json:"category"`
	ClassificationBasis  string   `json:"classification_basis"`
	ModificationReliable bool     `json:"modification_time_reliable"`
	Protected            bool     `json:"protected"`
	ProtectionReasons    []string `json:"protection_reasons"`
	modified             *time.Time
}

func category(p string, directory bool) string {
	if directory {
		return "directory"
	}
	lower := strings.ToLower(p)
	root := strings.Split(strings.TrimPrefix(lower, "/"), "/")[0]
	switch {
	case root == "sys" || root == "system":
		return "system"
	case root == "firmware" || strings.HasSuffix(lower, ".bin"):
		return "firmware"
	case root == "log" || root == "logs" || strings.HasSuffix(lower, ".log"):
		return "diagnostic_log"
	case root == "timelapse" && (strings.HasSuffix(lower, ".mp4") || strings.HasSuffix(lower, ".avi")):
		return "timelapse"
	case root == "ipcam" && (strings.HasSuffix(lower, ".mp4") || strings.HasSuffix(lower, ".avi")):
		return "camera_recording"
	case root == "model" && (strings.HasSuffix(lower, ".3mf") || strings.HasSuffix(lower, ".gcode")):
		return "user_model"
	case strings.HasSuffix(lower, ".gcode.3mf") || strings.HasSuffix(lower, ".gcode"):
		return "print_file"
	case strings.HasSuffix(lower, ".3mf"):
		return "user_model"
	case root == "cache" && strings.HasSuffix(lower, ".tmp"):
		return "cache"
	default:
		return "unknown"
	}
}

func parseModified(value string) *time.Time {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999"} {
		if t, err := time.Parse(layout, value); err == nil {
			return &t
		}
	}
	return nil
}

type Listing struct {
	Printer
	Directory          string    `json:"directory"`
	QueriedAt          time.Time `json:"queried_at"`
	Source             string    `json:"source"`
	Files              []File    `json:"files"`
	TotalMatching      int       `json:"total_matching"`
	Offset             int       `json:"offset"`
	NextOffset         *int      `json:"next_offset"`
	ScannedEntries     int       `json:"scanned_entries"`
	ScannedDirectories int       `json:"scanned_directories"`
	Complete           bool      `json:"complete"`
	Limitations        []string  `json:"limitations"`
}

type scan struct {
	files       []File
	directories int
	complete    bool
}

func (s *Service) scan(ctx context.Context, o ListOptions) (scan, error) {
	result := scan{files: []File{}, complete: true}
	type directory struct {
		path  string
		depth int
	}
	queue := []directory{{o.Directory, 0}}
	for len(queue) > 0 {
		if err := ctx.Err(); err != nil {
			return result, &Error{Code: "query_cancelled_or_timed_out"}
		}
		if result.directories >= maxDirectories {
			return result, &Error{Code: "directory_scan_limit_exceeded"}
		}
		current := queue[0]
		queue = queue[1:]
		var raw struct {
			Path     *string   `json:"path"`
			Warnings *[]string `json:"warnings"`
			Files    *[]struct {
				Name        *string `json:"name"`
				Path        *string `json:"path"`
				Size        *int64  `json:"size"`
				IsDirectory *bool   `json:"is_directory"`
				Mtime       *string `json:"mtime"`
			} `json:"files"`
		}
		endpoint := fmt.Sprintf("/printers/%d/files?%s", o.PrinterID, url.Values{"path": {current.path}}.Encode())
		if err := s.get(ctx, endpoint, &raw); err != nil {
			return result, err
		}
		if raw.Path == nil || *raw.Path != current.path || raw.Files == nil || raw.Warnings == nil {
			return result, &Error{Code: "invalid_or_unverifiable_directory_response"}
		}
		if len(*raw.Warnings) != 0 {
			return result, &Error{Code: "listing_unavailable_or_timed_out"}
		}
		result.directories++
		seen := map[string]bool{}
		for _, row := range *raw.Files {
			if row.Name == nil || row.Path == nil || row.IsDirectory == nil || *row.Name == "" || len(*row.Name) > 255 ||
				strings.Contains(*row.Name, "/") || *row.Name == "." || *row.Name == ".." {
				return result, &Error{Code: "invalid_directory_entry"}
			}
			expected := path.Join(current.path, *row.Name)
			if !validPath(*row.Path) || *row.Path != expected || seen[expected] || (row.Size != nil && *row.Size < 0) {
				return result, &Error{Code: "invalid_directory_entry"}
			}
			seen[expected] = true
			f := File{Name: *row.Name, Path: expected, SizeBytes: row.Size, ModifiedAt: row.Mtime, IsDirectory: *row.IsDirectory,
				Category: category(expected, *row.IsDirectory), ClassificationBasis: "path_and_extension_only",
				Protected: true, ProtectionReasons: []string{"cleanup_execution_unsupported", "provenance_and_job_associations_unverified"}}
			if f.ModifiedAt != nil {
				f.modified = parseModified(*f.ModifiedAt)
				if f.modified == nil {
					f.ModifiedAt = nil
				}
			}
			f.ProtectionReasons = append(f.ProtectionReasons, "modification_time_unreliable")
			if f.IsDirectory {
				f.SizeBytes = nil
				f.ProtectionReasons = append(f.ProtectionReasons, "directory_deletion_forbidden")
				if o.Recursive && current.depth < o.MaxDepth {
					queue = append(queue, directory{expected, current.depth + 1})
				} else {
					result.complete = false
				}
			}
			if f.Category != "print_file" {
				f.ProtectionReasons = append(f.ProtectionReasons, "protected_category")
			}
			result.files = append(result.files, f)
			if len(result.files) > maxEntries || len(queue)+result.directories > maxDirectories {
				return result, &Error{Code: "entry_or_directory_scan_limit_exceeded"}
			}
		}
	}
	return result, nil
}

func sortFiles(files []File, field string, desc bool) {
	slices.SortFunc(files, func(a, b File) int {
		cmp := 0
		switch field {
		case "size":
			if a.SizeBytes == nil || b.SizeBytes == nil {
				if a.SizeBytes == nil && b.SizeBytes != nil {
					return 1
				}
				if b.SizeBytes == nil && a.SizeBytes != nil {
					return -1
				}
			} else {
				switch {
				case *a.SizeBytes < *b.SizeBytes:
					cmp = -1
				case *a.SizeBytes > *b.SizeBytes:
					cmp = 1
				}
			}
		case "modified":
			if a.modified == nil || b.modified == nil {
				if a.modified == nil && b.modified != nil {
					return 1
				}
				if b.modified == nil && a.modified != nil {
					return -1
				}
			} else {
				cmp = a.modified.Compare(*b.modified)
			}
		default:
			cmp = strings.Compare(a.Name, b.Name)
		}
		if desc {
			cmp = -cmp
		}
		if cmp == 0 {
			cmp = strings.Compare(a.Path, b.Path)
		}
		return cmp
	})
}

func (s *Service) readFiles(ctx context.Context, o ListOptions) (Printer, scan, error) {
	p, err := s.printer(ctx, o.PrinterID)
	if err != nil {
		return p, scan{}, err
	}
	if !p.Connected {
		return p, scan{}, &Error{Code: "printer_offline"}
	}
	result, err := s.scan(ctx, o)
	return p, result, err
}

func (s *Service) List(ctx context.Context, options ListOptions) (Listing, error) {
	out := Listing{}
	o, err := options.normalized()
	if err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	p, result, err := s.readFiles(ctx, o)
	if err != nil {
		return out, err
	}
	files := []File{}
	for _, f := range result.files {
		if o.FileType == "" || (!f.IsDirectory && strings.HasSuffix(strings.ToLower(f.Name), "."+o.FileType)) {
			files = append(files, f)
		}
	}
	sortFiles(files, o.SortBy, o.Descending)
	total := len(files)
	start := min(o.Offset, total)
	end := min(start+o.Limit, total)
	out = Listing{Printer: p, Directory: o.Directory, QueriedAt: s.now().UTC(), Source: "BamBuddy printer files API / FTPS LIST",
		Files: files[start:end], TotalMatching: total, Offset: o.Offset, ScannedEntries: len(result.files),
		ScannedDirectories: result.directories, Complete: result.complete, Limitations: limitations()}
	out.Limitations = append(out.Limitations, "Pagination and sorting use a new bounded scan per request, not a stable cross-request snapshot; unknown values sort last.",
		"Complete refers only to the discovered subtree within depth limits; BamBuddy's LIST parser can omit unparsed entries or hide links.")
	if end < total {
		out.NextOffset = &end
	}
	return out, nil
}

func addBytes(total, size int64) (int64, error) {
	if size < 0 || total > math.MaxInt64-size {
		return 0, &Error{Code: "file_size_sum_overflow"}
	}
	return total + size, nil
}
