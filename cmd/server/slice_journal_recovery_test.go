package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

const recoveryJobCreatedAt = "2026-11-29T16:19:44.833937Z"

func orphanedJournal(t *testing.T, path string, placement *placementState) (*sliceGate, []byte) {
	t.Helper()
	state := sliceState{
		Active: 5, JobCreatedAt: recoveryJobCreatedAt,
		Validation: &sliceValidationPlan{Job: 5, Source: 323, CreatedAt: recoveryJobCreatedAt},
		Placement:  placement,
		Last: &completedPlacementState{Job: 4, Source: 322, Target: 74, File: 331,
			Filename: "previous.gcode.3mf", CreatedAt: "2026-11-28T16:19:44Z", Moved: true},
	}
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o400); err != nil {
		t.Fatal(err)
	}
	gate, err := loadSliceGate(path)
	if err != nil {
		t.Fatal(err)
	}
	return gate, raw
}

type recoveryLibraryFile struct {
	ID          int
	Folder      int
	CreatedAt   string
	SliceSource int
}

// serveRecoveryLibrary mirrors BamBuddy: listings omit metadata, exact-ID details include it.
func serveRecoveryLibrary(w http.ResponseWriter, r *http.Request, files []recoveryLibraryFile, failing map[int]bool) bool {
	if r.Method != http.MethodGet {
		return false
	}
	switch {
	case r.URL.Path == "/api/v1/library/folders":
		fmt.Fprint(w, `[{"id":74,"children":[]},{"id":80,"children":[]}]`)
		return true
	case r.URL.Path == "/api/v1/library/files":
		// Recovery must keep concurrent move/rename/upload out while scanning.
		if libraryWrites.TryLock() {
			libraryWrites.Unlock()
			http.Error(w, "library scan without libraryWrites", http.StatusInternalServerError)
			return true
		}
		folder := r.URL.Query().Get("folder_id")
		rows := []string{}
		for _, f := range files {
			if folder == fmt.Sprint(f.Folder) {
				rows = append(rows, fmt.Sprintf(`{"id":%d,"filename":"file-%d.3mf","folder_id":%d,"file_size":1}`, f.ID, f.ID, f.Folder))
			}
		}
		fmt.Fprintf(w, "[%s]", strings.Join(rows, ","))
		return true
	}
	for _, f := range files {
		if r.URL.Path != fmt.Sprintf("/api/v1/library/files/%d", f.ID) {
			continue
		}
		if failing[f.ID] {
			http.Error(w, "unavailable", http.StatusInternalServerError)
			return true
		}
		metadata := "null"
		if f.SliceSource > 0 {
			metadata = fmt.Sprintf(`{"sliced_from_library_file_id":%d}`, f.SliceSource)
		}
		fmt.Fprintf(w, `{"id":%d,"filename":"file-%d.3mf","folder_id":%d,"created_at":%q,"metadata":%s}`, f.ID, f.ID, f.Folder, f.CreatedAt, metadata)
		return true
	}
	return false
}

func TestRecoverSliceJournalTreatsAbsentJournalAsClear(t *testing.T) {
	path := filepath.Join(t.TempDir(), "slice-jobs.json")
	gate, err := loadSliceGate(path)
	if err != nil {
		t.Fatal(err)
	}
	client := bambuddy.New("http://127.0.0.1:1", "test")
	preview, err := gate.recoverJournal(context.Background(), client, SliceJournalRecoveryInput{})
	if err != nil || preview.JournalState != "absent" || preview.ManualConfirmationRequired || preview.RecoveryAvailable {
		t.Fatalf("absent journal was not treated as normal: %+v, %v", preview, err)
	}
	_, err = gate.recoverJournal(context.Background(), client, SliceJournalRecoveryInput{Confirm: true, ExpectedJournalSHA256: preview.JournalSHA256})
	if err == nil || !strings.Contains(err.Error(), "slice_journal_not_recoverable") || strings.Contains(err.Error(), "corrupt") {
		t.Fatalf("absent journal confirmation = %v, want not_recoverable", err)
	}
}

func TestRecoverOrphanedSliceJournalRequiresHashAndPreservesPriorPlacement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "slice-jobs.json")
	gate, original := orphanedJournal(t, path, &placementState{Source: 323, SourceFolder: intPtr(74), Target: 74, Filename: "new.gcode.3mf"})
	var submissions atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/slice-jobs/5":
			http.NotFound(w, r)
		case serveRecoveryLibrary(w, r, []recoveryLibraryFile{
			{ID: 323, Folder: 74, CreatedAt: "2026-11-01T10:00:00Z"},
			{ID: 331, Folder: 74, CreatedAt: "2026-11-29T15:00:00Z", SliceSource: 323},
			{ID: 340, Folder: 80, CreatedAt: "2026-11-30T10:00:00Z", SliceSource: 99},
		}, nil):
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/library/files/323/slice":
			submissions.Add(1)
			fmt.Fprint(w, `{"job_id":1}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/slice-jobs/1":
			fmt.Fprintf(w, `{"job_id":1,"source_id":323,"kind":"library_file","created_at":%q,"status":"queued"}`, recoveryJobCreatedAt)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := bambuddy.New(server.URL, "test")

	preview, err := gate.recoverJournal(context.Background(), client, SliceJournalRecoveryInput{})
	if err != nil || !preview.RecoveryAvailable || preview.JobStatus != "not_found_or_not_visible" ||
		preview.ResultFilesStatus != "none_found_in_visible_library" || preview.JournalSHA256 != sliceJournalSHA256(original) ||
		preview.UncertainSubmission == nil || *preview.UncertainSubmission {
		t.Fatalf("unexpected recovery preview: %+v, %v", preview, err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	changed := append(append([]byte(nil), original...), ' ')
	if err := os.WriteFile(path, changed, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := gate.recoverJournal(context.Background(), client, SliceJournalRecoveryInput{
		Confirm: true, ExpectedJournalSHA256: preview.JournalSHA256,
	}); err == nil || !strings.Contains(err.Error(), "journal_hash_changed") {
		t.Fatalf("changed journal was accepted: %v", err)
	}
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o400); err != nil {
		t.Fatal(err)
	}
	recovered, err := gate.recoverJournal(context.Background(), client, SliceJournalRecoveryInput{
		Confirm: true, ExpectedJournalSHA256: preview.JournalSHA256,
	})
	if err != nil || !recovered.Recovered || recovered.JournalState != "clear" || recovered.BackupName == "" {
		t.Fatalf("recovery failed: %+v, %v", recovered, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o400 {
		t.Fatalf("journal mode was not preserved: mode=%v", info.Mode().Perm())
	}
	backup, err := os.ReadFile(filepath.Join(filepath.Dir(path), recovered.BackupName))
	if err != nil || string(backup) != string(original) {
		t.Fatalf("recovery backup differs from original journal: %v", err)
	}
	backupInfo, err := os.Stat(filepath.Join(filepath.Dir(path), recovered.BackupName))
	if err != nil || backupInfo.Mode().Perm() != 0o400 {
		t.Fatalf("recovery backup mode was not preserved: %v, %v", backupInfo, err)
	}
	stateBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	state, err := decodeSliceState(stateBytes)
	if err != nil || state.Active != 0 || state.Last == nil || state.Last.File != 331 || state.Last.Job != 4 {
		t.Fatalf("recovery did not preserve independent placement history: %+v, %v", state, err)
	}
	if _, err := gate.submit(context.Background(), client, 323, map[string]any{"plate": 0}, nil); err != nil {
		t.Fatalf("new slice after recovery: %v", err)
	}
	if submissions.Load() != 1 {
		t.Fatalf("unexpected slice submissions %d", submissions.Load())
	}
}

func TestAtomicJournalWriteFailurePreservesTarget(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "slice-jobs.json")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	sentinelPath := filepath.Join(path, "sentinel")
	if err := os.WriteFile(sentinelPath, []byte("unchanged"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := atomicWriteJournal(path, []byte(`{"active_job_id":0}`), journalFileAttrs{mode: 0o600}); err == nil {
		t.Fatal("atomic rename over a directory unexpectedly succeeded")
	}
	content, err := os.ReadFile(sentinelPath)
	if err != nil || string(content) != "unchanged" {
		t.Fatalf("failed atomic write altered the destination: %q, %v", content, err)
	}
	temps, err := filepath.Glob(filepath.Join(dir, ".slice-jobs.json-*"))
	if err != nil || len(temps) != 0 {
		t.Fatalf("failed atomic write left temporary files: %v, %v", temps, err)
	}
}

func TestRecoverSliceJournalFailsClosedForUnsafeEvidence(t *testing.T) {
	for _, tc := range []struct {
		name         string
		status       int
		response     string
		placement    *placementState
		resultFiles  bool
		detailError  bool
		networkError bool
		wantStatus   string
		wantIdentity string
	}{
		{name: "running job", status: http.StatusOK, response: `{"job_id":5,"source_id":323,"kind":"library_file","created_at":"2026-11-29T16:19:44.833937Z","status":"running"}`, wantStatus: "running", wantIdentity: "matched"},
		{name: "completed job id reused", status: http.StatusOK, response: `{"job_id":5,"source_id":323,"kind":"library_file","created_at":"2026-11-29T17:19:44.833937Z","status":"completed"}`, wantStatus: "completed", wantIdentity: "mismatch"},
		{name: "completed job with result awaiting placement", status: http.StatusOK, response: `{"job_id":5,"source_id":323,"kind":"library_file","created_at":"2026-11-29T16:19:44.833937Z","status":"completed"}`, resultFiles: true, wantStatus: "completed", wantIdentity: "matched"},
		{name: "401", status: http.StatusUnauthorized, wantStatus: "unavailable"},
		{name: "403", status: http.StatusForbidden, wantStatus: "unavailable"},
		{name: "500", status: http.StatusInternalServerError, wantStatus: "unavailable"},
		{name: "network error", networkError: true, wantStatus: "unavailable"},
		{name: "started file move", status: http.StatusNotFound, placement: &placementState{Source: 323, SourceFolder: intPtr(74), Target: 75, Started: true}, wantStatus: "not_found_or_not_visible"},
		{name: "result file exists", status: http.StatusNotFound, resultFiles: true, wantStatus: "not_found_or_not_visible"},
		{name: "result provenance readback fails", status: http.StatusNotFound, resultFiles: true, detailError: true, wantStatus: "not_found_or_not_visible"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "slice-jobs.json")
			gate, _ := orphanedJournal(t, path, tc.placement)
			files := []recoveryLibraryFile{{ID: 323, Folder: 74, CreatedAt: "2026-11-01T10:00:00Z"}}
			if tc.resultFiles {
				// The result was moved away from the source folder after slicing.
				files = append(files, recoveryLibraryFile{ID: 334, Folder: 80, CreatedAt: "2026-11-29T16:25:00Z", SliceSource: 323})
			}
			failing := map[int]bool{}
			if tc.detailError {
				failing[334] = true
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/api/v1/slice-jobs/5":
					if tc.networkError {
						conn, _, err := w.(http.Hijacker).Hijack()
						if err == nil {
							_ = conn.Close()
						}
					} else if tc.status == http.StatusNotFound {
						http.NotFound(w, r)
					} else if tc.status != http.StatusOK {
						http.Error(w, "unavailable", tc.status)
					} else {
						fmt.Fprint(w, tc.response)
					}
				case serveRecoveryLibrary(w, r, files, failing):
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			preview, err := gate.recoverJournal(context.Background(), bambuddy.New(server.URL, "test"), SliceJournalRecoveryInput{})
			if err != nil || preview.JobStatus != tc.wantStatus || tc.wantIdentity != "" && preview.JobIdentity != tc.wantIdentity || preview.RecoveryAvailable {
				t.Fatalf("unsafe state became recoverable: %+v, %v", preview, err)
			}
			if tc.detailError {
				if preview.ResultFilesStatus != "provenance_unavailable" {
					t.Fatalf("failed provenance readback was not reported: %+v", preview)
				}
			} else if tc.resultFiles && (preview.ResultFilesStatus != "found" || len(preview.ResultFiles) != 1 || preview.ResultFiles[0]["folder_id"] == nil) {
				t.Fatalf("result file not reported: %+v", preview)
			}
			if tc.placement != nil && tc.placement.Started && preview.RecoveryAvailable {
				t.Fatal("started move was cleared")
			}
		})
	}
}

func TestRecoverSliceJournalNeverClearsUncertainSubmission(t *testing.T) {
	path := filepath.Join(t.TempDir(), "slice-jobs.json")
	state := sliceState{Uncertain: true, PendingSource: 323}
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	gate, err := loadSliceGate(path)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := gate.recoverJournal(context.Background(), bambuddy.New("http://127.0.0.1:1", "test"), SliceJournalRecoveryInput{})
	if err != nil || preview.JournalState != "uncertain_submission" || preview.RecoveryAvailable ||
		!preview.ManualConfirmationRequired || preview.JobStatus != "not_checked" {
		t.Fatalf("uncertain submission was not clearly blocked: %+v, %v", preview, err)
	}
	_, err = gate.recoverJournal(context.Background(), bambuddy.New("http://127.0.0.1:1", "test"), SliceJournalRecoveryInput{
		Confirm: true, ExpectedJournalSHA256: preview.JournalSHA256,
	})
	if err == nil || !strings.Contains(err.Error(), "uncertain_submission") {
		t.Fatalf("uncertain submission was cleared: %v", err)
	}
}

func TestRecoverSliceJournalRestoresValidBackupFromCorruptJournal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "slice-jobs.json")
	first := sliceState{Active: 2, JobCreatedAt: recoveryJobCreatedAt, Validation: &sliceValidationPlan{Job: 2, Source: 23, CreatedAt: recoveryJobCreatedAt}}
	firstRaw, _ := json.Marshal(first)
	if err := os.WriteFile(path, firstRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	gate, err := loadSliceGate(path)
	if err != nil {
		t.Fatal(err)
	}
	gate.active, gate.jobCreatedAt = 3, "2026-11-30T16:19:44Z"
	gate.validation = &sliceValidationPlan{Job: 3, Source: 24, CreatedAt: gate.jobCreatedAt}
	if err := gate.persist(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"active_job_id":`), 0o600); err != nil {
		t.Fatal(err)
	}
	gate, err = loadSliceGate(path)
	if err != nil || gate.journalError == "" {
		t.Fatalf("corrupt journal did not start in fail-closed mode: %v, %q", err, gate.journalError)
	}
	preview, err := gate.recoverJournal(context.Background(), bambuddy.New("http://127.0.0.1:1", "test"), SliceJournalRecoveryInput{})
	if err != nil || preview.JournalState != "corrupt" || len(preview.Backups) != 1 || preview.Backups[0].State != "valid" ||
		preview.UncertainSubmission != nil || !preview.RecoveryAvailable || !preview.ManualConfirmationRequired {
		t.Fatalf("backup preview: %+v, %v", preview, err)
	}
	restored, err := gate.recoverJournal(context.Background(), bambuddy.New("http://127.0.0.1:1", "test"), SliceJournalRecoveryInput{
		Confirm: true, ExpectedJournalSHA256: preview.JournalSHA256, RestoreBackupSHA256: preview.Backups[0].SHA256,
	})
	if err != nil || !restored.Recovered || gate.active != 2 || gate.validation.Source != 23 {
		t.Fatalf("backup restore failed: %+v, %v", restored, err)
	}
}

func TestSliceJournalWithoutGateFieldsIsNotValidBackup(t *testing.T) {
	for _, raw := range []string{`null`, `{}`, `{"unrelated":true}`, `{"active_job_id":0}`, `{"uncertain_submission":false}`,
		`{"active_job_id":null,"uncertain_submission":false}`, `{"active_job_id":0,"uncertain_submission":null}`} {
		if _, err := decodeSliceState([]byte(raw)); err == nil {
			t.Fatalf("journal %s was accepted without gate evidence", raw)
		}
		path := filepath.Join(t.TempDir(), "slice-jobs.json")
		if err := os.WriteFile(path, []byte(`{"active_job_id":`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path+".bak", []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		gate, err := loadSliceGate(path)
		if err != nil || gate.journalError == "" {
			t.Fatalf("corrupt journal did not start fail-closed: %v", err)
		}
		preview, err := gate.recoverJournal(context.Background(), bambuddy.New("http://127.0.0.1:1", "test"), SliceJournalRecoveryInput{})
		if err != nil || len(preview.Backups) != 1 || preview.Backups[0].State == "valid" || preview.RecoveryAvailable {
			t.Fatalf("backup %s offered for restore: %+v, %v", raw, preview, err)
		}
		_, err = gate.recoverJournal(context.Background(), bambuddy.New("http://127.0.0.1:1", "test"), SliceJournalRecoveryInput{
			Confirm: true, ExpectedJournalSHA256: preview.JournalSHA256, RestoreBackupSHA256: preview.Backups[0].SHA256,
		})
		if current, _ := os.ReadFile(path); err == nil || string(current) != `{"active_job_id":` || gate.journalError == "" {
			t.Fatalf("backup %s restored: %v, %q", raw, err, current)
		}
	}
	if _, err := decodeSliceState([]byte(`{"active_job_id":0,"uncertain_submission":false}`)); err != nil {
		t.Fatalf("minimal clear journal rejected: %v", err)
	}
}

func TestBackupRestoreCannotReplaceValidJournalOrKnownInMemoryWork(t *testing.T) {
	for _, corrupt := range []bool{false, true} {
		t.Run(map[bool]string{false: "valid_journal", true: "corrupt_with_live_gate"}[corrupt], func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "slice-jobs.json")
			gate, _ := orphanedJournal(t, path, nil)
			backupRaw, err := json.Marshal(sliceState{})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path+".bak", backupRaw, 0o600); err != nil {
				t.Fatal(err)
			}
			if corrupt {
				if err := os.Chmod(path, 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(`{"active_job_id":`), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			current, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			client := bambuddy.New("http://127.0.0.1:1", "test")
			preview, err := gate.recoverJournal(context.Background(), client, SliceJournalRecoveryInput{})
			if err != nil {
				t.Fatal(err)
			}
			if corrupt && preview.RecoveryAvailable {
				t.Fatal("backup restore was offered despite unresolved in-memory job")
			}
			_, err = gate.recoverJournal(context.Background(), client, SliceJournalRecoveryInput{
				Confirm: true, ExpectedJournalSHA256: sliceJournalSHA256(current),
				RestoreBackupSHA256: sliceJournalSHA256(backupRaw),
			})
			if err == nil || !strings.Contains(err.Error(), "slice_journal_restore") {
				t.Fatalf("unsafe backup restoration was accepted: %v", err)
			}
			after, err := os.ReadFile(path)
			if err != nil || string(after) != string(current) || gate.active != 5 {
				t.Fatalf("restore changed journal or discarded in-memory job: bytes=%q active=%d err=%v", after, gate.active, err)
			}
		})
	}
}

func TestBackupRestoreWriteFailureKeepsSliceGateClosed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "slice-jobs.json")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	backupRaw, err := json.Marshal(sliceState{})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".recovery-test.bak", backupRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	gate := &sliceGate{statePath: path}
	out := sliceJournalRecoveryPreview{
		JournalState: "corrupt",
		Backups:      []sliceJournalBackup{{Name: "slice-jobs.json.recovery-test.bak", SHA256: sliceJournalSHA256(backupRaw), State: "valid"}},
	}
	_, err = gate.restoreSliceJournalBackup(out, []byte(`{"active_job_id":`), journalFileAttrs{mode: 0o600}, true, sliceJournalSHA256(backupRaw))
	if err == nil || gate.journalError == "" {
		t.Fatalf("failed restore did not leave the gate closed: %v, %q", err, gate.journalError)
	}
}

func TestBackupListingAlwaysRetainsRollingBackup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "slice-jobs.json")
	raw := []byte(`{"active_job_id":0}`)
	if err := os.WriteFile(path+".bak", raw, 0o600); err != nil {
		t.Fatal(err)
	}
	for i := range 25 {
		name := filepath.Join(dir, fmt.Sprintf("slice-jobs.json.recovery-%02d.bak", i))
		if err := os.WriteFile(name, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	backups, err := listSliceJournalBackups(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(backups) != 20 {
		t.Fatalf("backup list size = %d, want 20", len(backups))
	}
	foundRolling, recoveryCount := false, 0
	for _, backup := range backups {
		if backup.Name == "slice-jobs.json.bak" {
			foundRolling = true
		} else if strings.HasPrefix(backup.Name, "slice-jobs.json.recovery-") {
			recoveryCount++
		}
	}
	if !foundRolling || recoveryCount != 19 {
		t.Fatalf("rolling backup not reserved: found=%t recovery_count=%d", foundRolling, recoveryCount)
	}
}

func TestBackupListingSelectsNewestByModificationTime(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "slice-jobs.json")
	raw := []byte(`{"active_job_id":0}`)
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for i := range 25 {
		// Random-looking suffixes: lexical order is the reverse of creation order.
		name := filepath.Join(dir, fmt.Sprintf("slice-jobs.json.recovery-%02d.bak", 99-i))
		if err := os.WriteFile(name, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(name, base.Add(time.Duration(i)*time.Minute), base.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	backups, err := listSliceJournalBackups(path)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, backup := range backups {
		names[backup.Name] = true
	}
	if len(backups) != 20 || !names["slice-jobs.json.recovery-75.bak"] || names["slice-jobs.json.recovery-99.bak"] {
		t.Fatalf("newest backups were not selected: %v", names)
	}
}

func TestBackupListingSupportsManualTimestampAndRejectsSymlinksAndLargeFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "slice-jobs.json")
	raw := []byte(`{"active_job_id":7,"uncertain_submission":false,"job_created_at":"2026-12-19T13:30:41Z","slice_validation":{"job":7,"source":323,"created_at":"2026-12-19T13:30:41Z","process_profile":{"state":"verified","reference":{"id":"test","name":"test","kind":"process"}}}}`)
	manual := filepath.Join(dir, "slice-jobs.json.bak-20261219-133041")
	if err := os.WriteFile(manual, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	unknown := filepath.Join(dir, "slice-jobs.json.bak-not-a-timestamp")
	if err := os.WriteFile(unknown, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	large := filepath.Join(dir, "slice-jobs.json.bak-20261218-133041")
	f, err := os.OpenFile(large, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(8<<20 + 1); err != nil {
		t.Fatal(err)
	}
	f.Close()
	target := filepath.Join(dir, "outside.json")
	if err := os.WriteFile(target, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "slice-jobs.json.bak-20261217-133041")); err != nil {
		t.Fatal(err)
	}
	backups, err := listSliceJournalBackups(path)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]sliceJournalBackup{}
	for _, backup := range backups {
		found[backup.Name] = backup
	}
	if found["slice-jobs.json.bak-20261219-133041"].State != "valid" ||
		found["slice-jobs.json.bak-20261219-133041"].ActiveJobID != 7 ||
		!strings.HasPrefix(found["slice-jobs.json.bak-20261219-133041"].CreatedAt, "2026-12-19") {
		t.Fatalf("manual backup missing or invalid: %v", found)
	}
	if found["slice-jobs.json.bak-not-a-timestamp"].State != "unknown_format" {
		t.Fatalf("unknown backup format not classified: %v", found)
	}
	if found["slice-jobs.json.bak-20261218-133041"].State != "invalid" ||
		!strings.Contains(found["slice-jobs.json.bak-20261218-133041"].Error, "8 MiB") {
		t.Fatalf("oversized backup not rejected: %v", found)
	}
	if found["slice-jobs.json.bak-20261217-133041"].State != "invalid" {
		t.Fatalf("symlink backup not rejected: %v", found)
	}
}

func TestConcurrentSliceSubmissionsRemainSerialized(t *testing.T) {
	var posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /api/v1/library/files/1/slice":
			posts.Add(1)
			fmt.Fprint(w, `{"job_id":1}`)
		case "GET /api/v1/slice-jobs/1":
			fmt.Fprintf(w, `{"job_id":1,"source_id":1,"kind":"library_file","created_at":%q,"status":"queued"}`, recoveryJobCreatedAt)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	gate, err := loadSliceGate(filepath.Join(t.TempDir(), "slice-jobs.json"))
	if err != nil {
		t.Fatal(err)
	}
	client := bambuddy.New(server.URL, "test")
	results := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := gate.submit(context.Background(), client, 1, map[string]any{}, nil)
			results <- err
		}()
	}
	var accepted, blocked int
	for range 2 {
		err := <-results
		if err == nil {
			accepted++
		} else if strings.Contains(err.Error(), "slice_job_active") {
			blocked++
		}
	}
	if accepted != 1 || blocked != 1 || posts.Load() != 1 {
		t.Fatalf("accepted=%d blocked=%d submissions=%d", accepted, blocked, posts.Load())
	}
}

func intPtr(n int) *int { return &n }
