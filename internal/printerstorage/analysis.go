package printerstorage

import (
	"context"
	"path"
	"slices"
	"time"
)

type Policy struct {
	MinAgeDays int `json:"min_age_days"`
	KeepLatest int `json:"keep_latest"`
}

func NewPolicy(age, keep *int) (Policy, error) {
	p := Policy{MinAgeDays: 7, KeepLatest: 5}
	if age != nil {
		p.MinAgeDays = *age
	}
	if keep != nil {
		p.KeepLatest = *keep
	}
	if p.MinAgeDays < 1 || p.MinAgeDays > 3650 || p.KeepLatest < 1 || p.KeepLatest > 1000 {
		return p, &Error{Code: "invalid_retention_parameters"}
	}
	return p, nil
}

type Usage struct {
	ListedBytes      int64 `json:"listed_file_bytes"`
	FileCount        int   `json:"file_count"`
	UnknownSizeCount int   `json:"unknown_size_count"`
}

type Analysis struct {
	Printer
	QueriedAt                 time.Time        `json:"queried_at"`
	Directory                 string           `json:"directory"`
	Source                    string           `json:"source"`
	Policy                    Policy           `json:"retention"`
	FileCount                 int              `json:"file_count"`
	ScannedDirectories        int              `json:"scanned_directories"`
	Complete                  bool             `json:"complete"`
	ListedBytes               int64            `json:"listed_file_bytes"`
	UnknownSizeCount          int              `json:"unknown_size_count"`
	ByDirectory               map[string]Usage `json:"by_directory"`
	ByCategory                map[string]Usage `json:"by_category"`
	LargestFiles              []File           `json:"largest_files"`
	OldestPrintFiles          []File           `json:"oldest_print_files"`
	PotentiallyDeletable      []File           `json:"potentially_deletable"`
	EstimatedReclaimableBytes int64            `json:"estimated_reclaimable_bytes"`
	ProtectedFiles            []File           `json:"protected_files"`
	CleanupCapability         string           `json:"cleanup_capability"`
	Limitations               []string         `json:"limitations"`
}

// retentionReasons only adds exclusions. It never grants deletion permission.
func retentionReasons(files []File, p Policy, now time.Time) map[string][]string {
	reasons := make(map[string][]string)
	reliable := []File{}
	orderKnown := true
	for _, f := range files {
		if f.Category != "print_file" || f.IsDirectory {
			continue
		}
		if !f.ModificationReliable || f.modified == nil || f.modified.After(now) {
			orderKnown = false
			reasons[f.Path] = append(reasons[f.Path], "reliable_modification_time_unavailable")
			continue
		}
		reliable = append(reliable, f)
		if !f.modified.Before(now.Add(-time.Duration(p.MinAgeDays) * 24 * time.Hour)) {
			reasons[f.Path] = append(reasons[f.Path], "minimum_age_not_exceeded")
		}
	}
	sortFiles(reliable, "modified", true)
	for i, f := range reliable {
		if !orderKnown {
			reasons[f.Path] = append(reasons[f.Path], "latest_order_unverifiable")
		}
		// Retain the whole boundary timestamp group rather than breaking ties by name.
		if i < p.KeepLatest || (len(reliable) >= p.KeepLatest && f.modified.Equal(*reliable[p.KeepLatest-1].modified)) {
			reasons[f.Path] = append(reasons[f.Path], "retained_latest")
		}
	}
	return reasons
}

func addUsage(usage map[string]Usage, key string, f File) error {
	u := usage[key]
	u.FileCount++
	if f.SizeBytes == nil {
		u.UnknownSizeCount++
	} else {
		var err error
		u.ListedBytes, err = addBytes(u.ListedBytes, *f.SizeBytes)
		if err != nil {
			return err
		}
	}
	usage[key] = u
	return nil
}

func (s *Service) Analyze(ctx context.Context, options ListOptions, policy Policy) (Analysis, error) {
	out := Analysis{}
	o, err := options.normalized()
	if err != nil {
		return out, err
	}
	if _, err := NewPolicy(&policy.MinAgeDays, &policy.KeepLatest); err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	printer, result, err := s.readFiles(ctx, o)
	if err != nil {
		return out, err
	}
	now := s.now().UTC()
	out = Analysis{Printer: printer, QueriedAt: now, Directory: o.Directory, Source: "BamBuddy printer files API / FTPS LIST",
		Policy: policy, Complete: result.complete, ScannedDirectories: result.directories,
		ByDirectory: map[string]Usage{}, ByCategory: map[string]Usage{}, LargestFiles: []File{}, OldestPrintFiles: []File{},
		PotentiallyDeletable: []File{}, ProtectedFiles: []File{}, CleanupCapability: "unsupported", Limitations: limitations()}
	out.Limitations = append(out.Limitations,
		"Byte totals cover listed regular-file hints only, not filesystem allocation; directory totals are direct children, not recursive sums.",
		"Oldest print files use best-effort LIST ordering, not verified age or last-use evidence.",
		"No delete directory/type allowlist is enabled. No file is proven disposable; zero reclaimable bytes is not proof that storage is empty.",
		"Complete describes the bounded discovered subtree only; unsupported LIST entries can be silently omitted upstream.")
	reasons := retentionReasons(result.files, policy, now)
	for _, f := range result.files {
		if f.IsDirectory {
			out.ProtectedFiles = append(out.ProtectedFiles, f)
			continue
		}
		out.FileCount++
		if f.SizeBytes == nil {
			out.UnknownSizeCount++
		} else {
			out.ListedBytes, err = addBytes(out.ListedBytes, *f.SizeBytes)
			if err != nil {
				return Analysis{}, err
			}
		}
		if err := addUsage(out.ByDirectory, path.Dir(f.Path), f); err != nil {
			return Analysis{}, err
		}
		if err := addUsage(out.ByCategory, f.Category, f); err != nil {
			return Analysis{}, err
		}
		f.ProtectionReasons = append(slices.Clone(f.ProtectionReasons), reasons[f.Path]...)
		out.ProtectedFiles = append(out.ProtectedFiles, f)
		out.LargestFiles = append(out.LargestFiles, f)
		if f.Category == "print_file" && f.modified != nil {
			out.OldestPrintFiles = append(out.OldestPrintFiles, f)
		}
	}
	sortFiles(out.LargestFiles, "size", true)
	sortFiles(out.OldestPrintFiles, "modified", false)
	out.LargestFiles = out.LargestFiles[:min(20, len(out.LargestFiles))]
	out.OldestPrintFiles = out.OldestPrintFiles[:min(20, len(out.OldestPrintFiles))]
	sortFiles(out.ProtectedFiles, "name", false)
	return out, nil
}
