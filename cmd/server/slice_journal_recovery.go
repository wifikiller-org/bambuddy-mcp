package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type SliceJournalRecoveryInput struct {
	Confirm               bool   `json:"confirm,omitempty" jsonschema:"Explicitly authorize the previewed recovery or backup restoration; defaults to read-only preview"`
	ExpectedJournalSHA256 string `json:"expected_journal_sha256,omitempty" jsonschema:"Exact journal_sha256 returned by the immediately preceding preview"`
	RestoreBackupSHA256   string `json:"restore_backup_sha256,omitempty" jsonschema:"Optional exact SHA-256 of a valid journal backup returned by preview; restores its state instead of clearing an orphan"`
}

type sliceBlockedError struct {
	Code                       string `json:"error_code"`
	JobID                      int    `json:"blocking_job_id,omitempty"`
	Reason                     string `json:"blocking_reason"`
	JournalState               string `json:"journal_state"`
	RecommendedAction          string `json:"recommended_next_action"`
	RecoveryAvailable          bool   `json:"recovery_available"`
	ManualConfirmationRequired bool   `json:"manual_confirmation_required"`
}

func (e *sliceBlockedError) Error() string {
	return fmt.Sprintf("%s: %s; blocking_job_id=%d; journal_state=%s; next_action=%s; recovery_available=%t; manual_confirmation_required=%t",
		e.Code, e.Reason, e.JobID, e.JournalState, e.RecommendedAction, e.RecoveryAvailable, e.ManualConfirmationRequired)
}

type sliceJournalBackup struct {
	Name        string `json:"name"`
	SHA256      string `json:"sha256,omitempty"`
	State       string `json:"state"`
	ActiveJobID int    `json:"active_job_id,omitempty"`
	CreatedAt   string `json:"created_at,omitempty"`
	Error       string `json:"error,omitempty"`
}

type sliceJournalRecoveryPreview struct {
	Mode                       string               `json:"mode"`
	JournalState               string               `json:"journal_state"`
	JournalSHA256              string               `json:"journal_sha256"`
	ActiveJobID                int                  `json:"active_job_id,omitempty"`
	JobCreatedAt               string               `json:"job_created_at,omitempty"`
	BamBuddyReachable          *bool                `json:"bambuddy_reachable,omitempty"`
	JobStatus                  string               `json:"job_status"`
	JobIdentity                string               `json:"job_identity"`
	SourceFileStatus           string               `json:"source_file_status"`
	ResultFilesStatus          string               `json:"result_files_status"`
	ResultFiles                []map[string]any     `json:"result_files"`
	PendingPlacement           map[string]any       `json:"pending_placement,omitempty"`
	UncertainSubmission        *bool                `json:"uncertain_submission"`
	RecoveryAvailable          bool                 `json:"recovery_available"`
	ManualConfirmationRequired bool                 `json:"manual_confirmation_required"`
	RecommendedActions         []string             `json:"recommended_actions"`
	Backups                    []sliceJournalBackup `json:"backups"`
	Recovered                  bool                 `json:"recovered,omitempty"`
	BackupName                 string               `json:"backup_name,omitempty"`
	RestoredBackupSHA256       string               `json:"restored_backup_sha256,omitempty"`
}

func registerSliceJournalRecovery(s *mcp.Server, c *bambuddy.Client, gate *sliceGate) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        "recover_slice_journal",
		Description: "Read-only by default: inspect the persistent slice journal, exact job identity/status, source and possible result files. Recovery requires confirm=true plus the unchanged preview journal_sha256. Uncertain submissions and started file operations cannot be discarded. Valid local backups can be restored by their previewed hash.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in SliceJournalRecoveryInput) (*mcp.CallToolResult, Output, error) {
		result, err := gate.recoverJournal(ctx, c, in)
		if err == nil {
			return nil, Output{result}, nil
		}
		var blocked *sliceBlockedError
		if errors.As(err, &blocked) {
			return structuredToolResult(&mcp.CallToolResult{
				IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: blocked.Error()}},
			}, map[string]any{"error": blocked})
		}
		return nil, Output{}, err
	})
}

func (g *sliceGate) recoverJournal(ctx context.Context, c *bambuddy.Client, in SliceJournalRecoveryInput) (sliceJournalRecoveryPreview, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	// Gate-before-library order: no move, rename or upload may change the
	// visible library between the result scan and the journal write.
	libraryWrites.Lock()
	defer libraryWrites.Unlock()
	out := sliceJournalRecoveryPreview{
		Mode: "preview", JournalState: "unavailable", JobStatus: "not_checked", JobIdentity: "unknown",
		SourceFileStatus: "not_checked", ResultFilesStatus: "not_checked",
		ResultFiles: []map[string]any{}, RecommendedActions: []string{}, Backups: []sliceJournalBackup{},
	}
	if g.statePath == "" {
		out.JournalState = "not_configured"
		out.UncertainSubmission = boolPointer(g.uncertain)
		out.RecommendedActions = []string{"Configure MCP_SLICE_STATE_FILE to enable persistent journal inspection and recovery."}
		return out, nil
	}

	raw, attrs, exists, err := readSliceJournal(g.statePath)
	if err != nil {
		return out, fmt.Errorf("read slice journal: %w", err)
	}
	out.JournalSHA256 = sliceJournalSHA256(raw)
	state, stateErr := decodeSliceState(raw)
	if !exists {
		out.JournalState = "absent"
		state, stateErr = sliceState{}, nil
	} else if stateErr != nil {
		out.JournalState = "corrupt"
		out.RecommendedActions = append(out.RecommendedActions, "Do not submit a slice. Restore a verified backup by its previewed SHA-256; a corrupt journal cannot safely establish whether a job is active.")
	}
	out.Backups, err = listSliceJournalBackups(g.statePath)
	if err != nil {
		return out, fmt.Errorf("list slice journal backups: %w", err)
	}
	if stateErr == nil {
		out.ActiveJobID, out.JobCreatedAt, out.UncertainSubmission = state.Active, state.JobCreatedAt, boolPointer(state.Uncertain)
		if state.Active == 0 && !state.Uncertain {
			if exists {
				out.JournalState = "clear"
			}
		} else if state.Uncertain {
			out.JournalState = "uncertain_submission"
		} else if state.Placement != nil {
			out.JournalState = "placement_pending"
			out.PendingPlacement = map[string]any{
				"source_id": state.Placement.Source, "source_folder_id": state.Placement.SourceFolder,
				"target_folder_id": state.Placement.Target, "requested_filename": state.Placement.Filename,
				"move_may_have_started": state.Placement.Started,
			}
		} else if state.Active > 0 {
			out.JournalState = "active"
		}
	}

	if in.Confirm {
		if subtle.ConstantTimeCompare([]byte(out.JournalSHA256), []byte(in.ExpectedJournalSHA256)) != 1 || in.ExpectedJournalSHA256 == "" {
			return out, &sliceBlockedError{Code: "slice_journal_hash_changed", Reason: "the journal no longer matches the previewed SHA-256",
				JournalState: out.JournalState, RecommendedAction: "Call recover_slice_journal again in preview mode and review the new journal hash.",
				RecoveryAvailable: true, ManualConfirmationRequired: true}
		}
		if in.RestoreBackupSHA256 != "" {
			if stateErr == nil {
				return out, &sliceBlockedError{Code: "slice_journal_restore_requires_corrupt", Reason: "backup restoration is only allowed when the on-disk journal is corrupt",
					JournalState: out.JournalState, RecommendedAction: "Use orphan recovery for a verified missing job; do not replace a valid journal with historical state.",
					RecoveryAvailable: false, ManualConfirmationRequired: true}
			}
			if g.active > 0 || g.uncertain || g.placement != nil {
				return out, &sliceBlockedError{Code: "slice_journal_restore_has_live_work", JobID: g.active, Reason: "the in-memory slice gate contains unresolved job or placement state",
					JournalState: "in_memory_work", RecommendedAction: "Reconcile the in-memory job or placement with BamBuddy before restoring any backup.",
					RecoveryAvailable: false, ManualConfirmationRequired: true}
			}
			return g.restoreSliceJournalBackup(out, raw, attrs, exists, in.RestoreBackupSHA256)
		}
	}
	if stateErr != nil {
		knownGateWork := g.active > 0 || g.uncertain || g.placement != nil
		for _, backup := range out.Backups {
			if backup.State == "valid" && !knownGateWork {
				out.RecoveryAvailable = true
				break
			}
		}
		out.ManualConfirmationRequired = true
		if knownGateWork {
			out.RecommendedActions = append(out.RecommendedActions, "The in-memory slice gate contains unresolved work; do not restore an older backup or submit another slice.")
		}
		if in.Confirm {
			return out, &sliceBlockedError{Code: "slice_journal_corrupt", Reason: "a corrupt journal cannot be cleared because its active-job state is unknown",
				JournalState: "corrupt", RecommendedAction: "Restore a valid backup using restore_backup_sha256 and the unchanged journal hash.",
				RecoveryAvailable: out.RecoveryAvailable, ManualConfirmationRequired: true}
		}
		return out, nil
	}
	if state.Uncertain {
		out.JobStatus, out.JobIdentity, out.ResultFilesStatus = "not_checked", "unknown", "not_checked_uncertain_submission"
		out.ManualConfirmationRequired = true
		out.RecommendedActions = append(out.RecommendedActions, "A submission outcome is uncertain; reconcile the original request in BamBuddy. It cannot be cleared by journal recovery.")
		if in.Confirm {
			return out, &sliceBlockedError{Code: "slice_journal_uncertain_submission", Reason: "the journal records a submission whose outcome is unknown",
				JournalState: out.JournalState, RecommendedAction: strings.Join(out.RecommendedActions, " "),
				RecoveryAvailable: false, ManualConfirmationRequired: true}
		}
		return out, nil
	}
	if !exists || state.Active == 0 {
		if in.Confirm {
			return out, &sliceBlockedError{Code: "slice_journal_not_recoverable", Reason: "there is no active slice job to clear",
				JournalState: out.JournalState, RecommendedAction: "No journal recovery is needed.",
				RecoveryAvailable: false, ManualConfirmationRequired: false}
		}
		out.RecommendedActions = append(out.RecommendedActions, "No active slice job is recorded; no journal mutation is needed.")
		return out, nil
	}

	if err := g.inspectJournalJob(ctx, c, &out, state); err != nil {
		out.RecommendedActions = append(out.RecommendedActions, err.Error())
		return out, nil
	}
	out.RecoveryAvailable = g.canClearJournal(state, out)
	if out.RecoveryAvailable {
		out.ManualConfirmationRequired = true
		out.RecommendedActions = append(out.RecommendedActions, "Verify in BamBuddy that no job with this identity is active, then call recover_slice_journal with confirm=true and this exact journal_sha256.")
	} else if state.Uncertain {
		out.RecommendedActions = append(out.RecommendedActions, "Do not clear an uncertain submission; reconcile it against BamBuddy before any new slice.")
	} else if state.Placement != nil && state.Placement.Started {
		out.RecommendedActions = append(out.RecommendedActions, "A file move may have started; inspect the exact result in BamBuddy and do not clear or repeat the placement.")
	} else if out.JobStatus == "running" || out.JobStatus == "queued" {
		out.RecommendedActions = append(out.RecommendedActions, "Poll the exact active job with get_slice_status; do not clear it.")
	} else if out.ResultFilesStatus == "found" {
		out.RecommendedActions = append(out.RecommendedActions, "Inspect the listed file(s) and resume exact-job placement with get_slice_status when identity is available; do not clear the journal.")
	} else {
		out.RecommendedActions = append(out.RecommendedActions, "Recovery is not sufficiently verified; preserve the journal and inspect BamBuddy before proceeding.")
	}

	if in.Confirm {
		if !out.RecoveryAvailable {
			return out, &sliceBlockedError{Code: "slice_journal_recovery_not_safe", JobID: state.Active, Reason: "the current evidence does not establish a safe orphaned job state",
				JournalState: out.JournalState, RecommendedAction: strings.Join(out.RecommendedActions, " "),
				RecoveryAvailable: false, ManualConfirmationRequired: true}
		}
		if !journalStateMatchesGate(g.snapshot(), state) || g.journalError != "" {
			return out, &sliceBlockedError{Code: "slice_journal_in_memory_mismatch", JobID: state.Active, Reason: "the in-memory slice gate differs from the journal on disk",
				JournalState: "in_memory_mismatch", RecommendedAction: "Restart the MCP server after preserving the journal, then preview recovery again.",
				RecoveryAvailable: false, ManualConfirmationRequired: true}
		}
		clean := state
		clean.Active, clean.JobCreatedAt, clean.Validation, clean.Placement = 0, "", nil, nil
		clean.Uncertain, clean.PendingSource, clean.PendingFolder, clean.PendingName = false, 0, nil, ""
		encoded, err := json.Marshal(clean)
		if err != nil {
			return out, fmt.Errorf("encode recovered slice journal: %w", err)
		}
		backupName, err := backupSliceJournal(g.statePath, raw, attrs)
		if err != nil {
			return out, fmt.Errorf("create recovery backup: %w", err)
		}
		out.BackupName = filepath.Base(backupName)
		if err := atomicWriteJournal(g.statePath, encoded, attrs); err != nil {
			g.journalError = "recovery write outcome is unconfirmed"
			return out, fmt.Errorf("write recovered slice journal: %w; recovery backup: %s", err, out.BackupName)
		}
		readback, err := os.ReadFile(g.statePath)
		verified, decodeErr := decodeSliceState(readback)
		if err != nil || decodeErr != nil || !bytesEqualJSONState(verified, clean) {
			g.journalError = "recovery readback is unconfirmed"
			return out, fmt.Errorf("recovered journal readback failed (read error %v, decode error %v); recovery backup: %s", err, decodeErr, out.BackupName)
		}
		applySliceState(g, verified)
		g.journalError = ""
		out.Mode, out.JournalState, out.JournalSHA256, out.Recovered = "recovered", "clear", sliceJournalSHA256(readback), true
		out.ActiveJobID, out.JobCreatedAt, out.UncertainSubmission = 0, "", boolPointer(false)
		out.RecoveryAvailable, out.ManualConfirmationRequired = false, false
		out.RecommendedActions = []string{"Journal readback verified. Existing result files were not changed; a new slice may be submitted."}
		return out, nil
	}
	return out, nil
}

func (g *sliceGate) inspectJournalJob(ctx context.Context, c *bambuddy.Client, out *sliceJournalRecoveryPreview, state sliceState) error {
	if state.Active < 1 {
		return nil
	}
	jobRaw, jobErr := c.JSON(ctx, http.MethodGet, fmt.Sprintf("/slice-jobs/%d", state.Active), nil)
	if jobErr == nil {
		reachable := true
		out.BamBuddyReachable = &reachable
		job, ok := jobRaw.(map[string]any)
		if !ok {
			out.JobStatus, out.JobIdentity = "invalid_response", "unknown"
			return fmt.Errorf("BamBuddy returned an invalid response for the active job")
		}
		out.JobStatus, _ = job["status"].(string)
		if job["job_id"] == float64(state.Active) && job["kind"] == "library_file" && state.Validation != nil &&
			state.Validation.Job == state.Active && state.Validation.CreatedAt == state.JobCreatedAt &&
			job["source_id"] == float64(state.Validation.Source) && job["created_at"] == state.JobCreatedAt {
			out.JobIdentity = "matched"
		} else {
			out.JobIdentity = "mismatch"
			return fmt.Errorf("the returned job ID, kind, source or creation time does not match the journal; do not clear it")
		}
		if out.JobStatus == "completed" || out.JobStatus == "failed" {
			out.RecommendedActions = append(out.RecommendedActions, "Use get_slice_status on this exact, identity-matched terminal job to finish or verify its result.")
		}
	} else {
		var httpErr *bambuddy.HTTPError
		if !errors.As(jobErr, &httpErr) || httpErr.Status != http.StatusNotFound {
			out.JobStatus = "unavailable"
			return fmt.Errorf("job status was not a definitive not-found response (%v); transient, authentication and server errors cannot authorize recovery", jobErr)
		}
		out.JobStatus, out.JobIdentity = "not_found_or_not_visible", "unknown"
	}

	sourceID := 0
	if state.Validation != nil {
		sourceID = state.Validation.Source
	}
	if sourceID == 0 && state.Placement != nil {
		sourceID = state.Placement.Source
	}
	if sourceID == 0 && state.Uncertain {
		sourceID = state.PendingSource
	}
	if sourceID < 1 {
		out.SourceFileStatus = "source_identity_unavailable"
		return fmt.Errorf("the journal does not contain a verified source file ID")
	}
	if _, sourceErr := readLibraryFile(ctx, c, sourceID); sourceErr != nil {
		out.SourceFileStatus = "unavailable"
		return fmt.Errorf("the source file could not be read to confirm BamBuddy availability (%v)", sourceErr)
	}
	out.SourceFileStatus = "verified"
	reachable := true
	out.BamBuddyReachable = &reachable

	// Results may have been moved, and list responses omit slice provenance, so every
	// visible file is read back by exact ID.
	rawFiles, filesErr := allLibraryFiles(ctx, c, FolderFilter{})
	if filesErr != nil {
		out.ResultFilesStatus = "unavailable"
		return fmt.Errorf("possible result files could not be enumerated (%v)", filesErr)
	}
	files, ok := rawFiles.([]any)
	if !ok {
		out.ResultFilesStatus = "invalid_response"
		return fmt.Errorf("BamBuddy returned an invalid library file listing")
	}
	jobCreated, jobCreatedErr := time.Parse(time.RFC3339Nano, state.JobCreatedAt)
	historical := 0
	for _, rawFile := range files {
		entry, ok := rawFile.(map[string]any)
		id, idOK := entry["id"].(float64)
		if !ok || !idOK || id < 1 || id != float64(int(id)) {
			out.ResultFilesStatus = "invalid_response"
			return fmt.Errorf("BamBuddy returned an invalid library file entry")
		}
		if int(id) == sourceID {
			continue
		}
		detail, err := readRecoveryCandidateFile(ctx, c, int(id))
		if err != nil {
			out.ResultFilesStatus = "provenance_unavailable"
			return fmt.Errorf("library file %d could not be read back to check slice provenance (%v)", int(id), err)
		}
		if detail.Metadata == nil || detail.Metadata.SliceSource != sourceID {
			continue
		}
		if created, err := time.Parse(time.RFC3339Nano, detail.CreatedAt); jobCreatedErr == nil && err == nil && created.Before(jobCreated) {
			historical++
			continue
		}
		out.ResultFiles = append(out.ResultFiles, map[string]any{
			"id": detail.ID, "filename": detail.Filename, "folder_id": detail.Folder, "created_at": detail.CreatedAt,
			"source_id": sourceID, "job_id": state.Active, "job_identity_verified": false,
		})
	}
	if historical > 0 {
		out.RecommendedActions = append(out.RecommendedActions, fmt.Sprintf("%d older result file(s) from the same source predate this job and were not attributed to it.", historical))
	}
	if len(out.ResultFiles) == 0 {
		out.ResultFilesStatus = "none_found_in_visible_library"
	} else {
		out.ResultFilesStatus = "found"
	}
	return nil
}

type recoveryCandidateFile struct {
	ID        int             `json:"id"`
	Filename  string          `json:"filename"`
	Folder    json.RawMessage `json:"folder_id"`
	CreatedAt string          `json:"created_at"`
	Metadata  *struct {
		SliceSource int `json:"sliced_from_library_file_id"`
	} `json:"metadata"`
}

func readRecoveryCandidateFile(ctx context.Context, c *bambuddy.Client, id int) (recoveryCandidateFile, error) {
	var f recoveryCandidateFile
	err := c.DecodeJSON(ctx, http.MethodGet, fmt.Sprintf("/library/files/%d", id), nil, &f)
	if err == nil && (f.ID != id || f.Filename == "" || len(f.Folder) == 0) {
		err = fmt.Errorf("invalid readback for library file %d", id)
	}
	return f, err
}

func (g *sliceGate) canClearJournal(state sliceState, out sliceJournalRecoveryPreview) bool {
	if state.Active < 1 || state.Uncertain || state.Validation == nil || state.Validation.Source < 1 ||
		state.JobCreatedAt == "" || out.JobStatus != "not_found_or_not_visible" || out.JobIdentity != "unknown" ||
		out.SourceFileStatus != "verified" || out.ResultFilesStatus != "none_found_in_visible_library" || len(out.ResultFiles) != 0 {
		return false
	}
	if state.Placement != nil && state.Placement.Started {
		return false
	}
	return true
}

func readSliceJournal(path string) ([]byte, journalFileAttrs, bool, error) {
	attrs, err := journalAttrs(path)
	if err != nil {
		return nil, journalFileAttrs{}, false, err
	}
	if !attrs.exists {
		return []byte{}, attrs, false, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, attrs, true, err
	}
	return raw, attrs, true, nil
}

func listSliceJournalBackups(path string) ([]sliceJournalBackup, error) {
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	base := filepath.Base(path)
	type candidate struct {
		name    string
		modTime time.Time
		created string
	}
	var candidates []candidate
	var rollingBackup string
	for _, entry := range entries {
		name := entry.Name()
		if name == base+".bak" {
			rollingBackup = filepath.Join(filepath.Dir(path), name)
		} else if strings.HasPrefix(name, base+".recovery-") && strings.HasSuffix(name, ".bak") {
			item := candidate{name: filepath.Join(filepath.Dir(path), name)}
			if info, err := entry.Info(); err == nil {
				item.modTime = info.ModTime()
			}
			candidates = append(candidates, item)
		} else if strings.HasPrefix(name, base+".bak-") {
			item := candidate{name: filepath.Join(filepath.Dir(path), name)}
			suffix := strings.TrimPrefix(name, base+".bak-")
			if stamp, err := time.ParseInLocation("20060102-150405", suffix, time.Local); err == nil {
				item.created = stamp.UTC().Format(time.RFC3339)
				item.modTime = stamp
			} else {
				item.created = "unknown"
			}
			if info, err := entry.Info(); err == nil {
				if item.modTime.IsZero() {
					item.modTime = info.ModTime()
				}
			}
			candidates = append(candidates, item)
		}
	}
	// Recovery backup names carry random suffixes, so recency comes from the file timestamp.
	sort.SliceStable(candidates, func(i, j int) bool {
		if !candidates[i].modTime.Equal(candidates[j].modTime) {
			return candidates[i].modTime.After(candidates[j].modTime)
		}
		return candidates[i].name > candidates[j].name
	})
	limit := 20
	if rollingBackup != "" {
		limit--
	}
	if len(candidates) > limit {
		candidates = candidates[:limit]
	}
	names := make([]string, 0, len(candidates)+1)
	createdByName := map[string]string{}
	for _, item := range candidates {
		names = append(names, item.name)
		createdByName[item.name] = item.created
	}
	if rollingBackup != "" {
		names = append(names, rollingBackup)
	}
	sort.Strings(names)
	out := make([]sliceJournalBackup, 0, len(names))
	for _, name := range names {
		item := sliceJournalBackup{Name: filepath.Base(name), State: "invalid"}
		if createdByName[name] != "" {
			item.CreatedAt = createdByName[name]
		}
		info, err := os.Lstat(name)
		if err != nil || !info.Mode().IsRegular() {
			item.Error = "backup is not a readable regular file"
			out = append(out, item)
			continue
		}
		if info.Size() > 8<<20 {
			item.Error = "backup exceeds 8 MiB size limit"
			out = append(out, item)
			continue
		}
		if item.CreatedAt == "unknown" {
			item.State = "unknown_format"
			item.Error = "manual backup name does not match slice-jobs.json.bak-YYYYMMDD-HHMMSS"
			out = append(out, item)
			continue
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			item.Error = err.Error()
			out = append(out, item)
			continue
		}
		item.SHA256 = sliceJournalSHA256(raw)
		state, err := decodeSliceState(raw)
		if err != nil {
			item.Error = err.Error()
			out = append(out, item)
			continue
		}
		item.State, item.ActiveJobID = "valid", state.Active
		out = append(out, item)
	}
	return out, nil
}

func (g *sliceGate) restoreSliceJournalBackup(out sliceJournalRecoveryPreview, current []byte, attrs journalFileAttrs, exists bool, expectedBackupSHA string) (sliceJournalRecoveryPreview, error) {
	if !exists {
		return out, &sliceBlockedError{Code: "slice_journal_backup_unavailable", Reason: "the current journal is absent; backup restoration from this preview requires an existing journal hash",
			JournalState: out.JournalState, RecommendedAction: "Review available backups and use an explicit recovery procedure.",
			RecoveryAvailable: false, ManualConfirmationRequired: true}
	}
	matches := []sliceJournalBackup{}
	for _, backup := range out.Backups {
		if backup.State == "valid" && subtle.ConstantTimeCompare([]byte(backup.SHA256), []byte(expectedBackupSHA)) == 1 {
			matches = append(matches, backup)
		}
	}
	if len(matches) != 1 {
		return out, &sliceBlockedError{Code: "slice_journal_backup_ambiguous", Reason: "the selected backup hash does not identify exactly one valid backup",
			JournalState: out.JournalState, RecommendedAction: "Preview the journal and select a unique valid backup SHA-256.",
			RecoveryAvailable: false, ManualConfirmationRequired: true}
	}
	backupPath := filepath.Join(filepath.Dir(g.statePath), matches[0].Name)
	backup, err := os.ReadFile(backupPath)
	if err != nil || sliceJournalSHA256(backup) != expectedBackupSHA {
		return out, fmt.Errorf("selected journal backup changed or cannot be read: %v", err)
	}
	restored, err := decodeSliceState(backup)
	if err != nil {
		return out, fmt.Errorf("selected journal backup is invalid: %w", err)
	}
	backupName, err := backupSliceJournal(g.statePath, current, attrs)
	if err != nil {
		return out, fmt.Errorf("preserve current journal before backup restoration: %w", err)
	}
	g.journalError = "backup restoration outcome is unconfirmed"
	if err := atomicWriteJournal(g.statePath, backup, attrs); err != nil {
		return out, fmt.Errorf("restore journal backup %s (current journal backup %s): %w", matches[0].Name, filepath.Base(backupName), err)
	}
	readback, err := os.ReadFile(g.statePath)
	if err != nil || sliceJournalSHA256(readback) != expectedBackupSHA {
		return out, fmt.Errorf("restored journal backup readback failed: %v", err)
	}
	verified, err := decodeSliceState(readback)
	if err != nil || !bytesEqualJSONState(verified, restored) {
		return out, fmt.Errorf("restored journal state readback failed: %v", err)
	}
	applySliceState(g, verified)
	g.journalError = ""
	out.Mode, out.JournalState, out.JournalSHA256 = "backup_restored", "restored", sliceJournalSHA256(readback)
	out.ActiveJobID, out.JobCreatedAt, out.UncertainSubmission = verified.Active, verified.JobCreatedAt, boolPointer(verified.Uncertain)
	out.Recovered, out.BackupName, out.RestoredBackupSHA256 = true, filepath.Base(backupName), expectedBackupSHA
	out.RecoveryAvailable, out.ManualConfirmationRequired = false, false
	out.RecommendedActions = []string{"Verified backup restored and read back. Reinspect the exact restored job before any new slice."}
	return out, nil
}

func boolPointer(value bool) *bool {
	return &value
}

func journalStateMatchesGate(a, b sliceState) bool {
	left, leftErr := json.Marshal(a)
	right, rightErr := json.Marshal(b)
	return leftErr == nil && rightErr == nil && subtle.ConstantTimeCompare(left, right) == 1
}

func bytesEqualJSONState(a, b sliceState) bool {
	return reflect.DeepEqual(a, b)
}
