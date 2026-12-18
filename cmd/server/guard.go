package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

// A single outstanding MCP slice job. An optional durable journal preserves
// the guard across restarts of one MCP replica.
type sliceGate struct {
	mu            sync.Mutex
	active        int
	uncertain     bool
	pendingSource int
	pendingFolder *int
	pendingName   string
	placement     *slicePlacement
	lastPlacement *slicePlacement
	statePath     string
	journalError  string
	jobCreatedAt  string
	validation    *sliceValidationPlan
}

func (g *sliceGate) submit(ctx context.Context, c *bambuddy.Client, source int, input any, folder *int, plans ...*sliceValidationPlan) (any, error) {
	return g.submitWithNaming(ctx, c, source, input, folder, sliceNaming{}, plans...)
}

func (g *sliceGate) submitWithNaming(ctx context.Context, c *bambuddy.Client, source int, input any, folder *int, naming sliceNaming, plans ...*sliceValidationPlan) (any, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.journalError != "" {
		return nil, &sliceBlockedError{Code: "slice_journal_unreadable", Reason: "the persistent journal could not be decoded or verified",
			JournalState: "unreadable", RecommendedAction: "Call recover_slice_journal in preview mode and restore a verified backup if available.",
			RecoveryAvailable: true, ManualConfirmationRequired: true}
	}
	named := naming.filename != "" || naming.strategy != ""
	if named && g.statePath == "" {
		return nil, fmt.Errorf("named slice output requires MCP_SLICE_STATE_FILE")
	}
	if folder != nil && *folder < 1 {
		return nil, fmt.Errorf("positive destination folder ID required")
	}
	if g.uncertain {
		return nil, &sliceBlockedError{Code: "slice_submission_uncertain", Reason: fmt.Sprintf("the previous submission outcome is unknown for source file %d", g.pendingSource),
			JournalState: "uncertain_submission", RecommendedAction: "Call recover_slice_journal in preview mode and reconcile the submission with BamBuddy; do not submit another slice.",
			RecoveryAvailable: true, ManualConfirmationRequired: true}
	}
	if g.active > 0 {
		if g.placement != nil {
			return nil, &sliceBlockedError{Code: "slice_job_placement_pending", JobID: g.active, Reason: "the active slice job has unresolved result placement",
				JournalState: "placement_pending", RecommendedAction: "Call get_slice_status for this exact job; if it is missing, preview recover_slice_journal.",
				RecoveryAvailable: true, ManualConfirmationRequired: true}
		}
		v, e := c.JSON(ctx, "GET", fmt.Sprintf("/slice-jobs/%d", g.active), nil)
		if e != nil {
			return nil, &sliceBlockedError{Code: "slice_job_status_unavailable", JobID: g.active, Reason: fmt.Sprintf("the active job status could not be verified: %v", e),
				JournalState: "active", RecommendedAction: "Call recover_slice_journal in preview mode; do not resubmit until the journal is reconciled.",
				RecoveryAvailable: true, ManualConfirmationRequired: true}
		}
		m, ok := v.(map[string]any)
		if !ok || (g.jobCreatedAt != "" && m["created_at"] != g.jobCreatedAt) {
			return nil, &sliceBlockedError{Code: "slice_job_identity_unverified", JobID: g.active, Reason: "the active job identity does not match the journal",
				JournalState: "active_identity_mismatch", RecommendedAction: "Inspect the exact job and journal; preview recover_slice_journal.",
				RecoveryAvailable: true, ManualConfirmationRequired: true}
		}
		status, _ := m["status"].(string)
		if status != "completed" && status != "failed" {
			return nil, &sliceBlockedError{Code: "slice_job_active", JobID: g.active, Reason: "the referenced slice job is still active",
				JournalState: status, RecommendedAction: "Poll this exact job with get_slice_status.",
				RecoveryAvailable: false, ManualConfirmationRequired: true}
		}
		g.active, g.jobCreatedAt = 0, ""
	}
	var placement *slicePlacement
	if folder != nil || named {
		// Keep the gate-before-library lock order used by result placement.
		libraryWrites.Lock()
		defer libraryWrites.Unlock()
		var err error
		placement, err = planSlicePlacement(ctx, c, source, folder, naming)
		if err != nil {
			return nil, err
		}
	}
	g.uncertain, g.pendingSource, g.pendingFolder = true, source, folder
	if named {
		g.pendingName = placement.filename
		g.pendingFolder = placement.destination()
	}
	if err := g.persist(); err != nil {
		return nil, err
	}
	v, e := c.JSON(ctx, "POST", fmt.Sprintf("/library/files/%d/slice", source), input)
	if e != nil {
		return nil, e
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("missing job ID")
	}
	id, ok := m["job_id"].(float64)
	if !ok || id < 1 || id > 2147483647 || float64(int(id)) != id {
		return nil, fmt.Errorf("invalid job ID")
	}
	if g.statePath != "" || len(plans) != 0 {
		status, err := c.JSON(ctx, "GET", fmt.Sprintf("/slice-jobs/%d", int(id)), nil)
		job, _ := status.(map[string]any)
		created, _ := job["created_at"].(string)
		_, parseErr := time.Parse(time.RFC3339Nano, created)
		if err != nil || parseErr != nil || job["job_id"] != id || job["kind"] != "library_file" || job["source_id"] != float64(source) {
			return nil, fmt.Errorf("slice job %d accepted but identity could not be verified; reconcile in BamBuddy", int(id))
		}
		g.jobCreatedAt = created
	}

	g.active = int(id)
	if len(plans) != 0 {
		g.validation = plans[0]
		g.validation.Job = g.active
		g.validation.CreatedAt = g.jobCreatedAt
	} else {
		g.validation = nil
	}
	g.uncertain, g.pendingSource, g.pendingFolder = false, 0, nil
	g.pendingName = ""
	g.placement = placement
	if placement != nil {
		placement.job = g.active
		m["target_folder_id"] = placement.targetValue()
		if named {
			m["requested_filename"] = placement.filename
		}
	}
	if err := g.persist(); err != nil {
		// The job already exists. Keep the in-memory gate and report the
		// exact job ID so the caller can reconcile the persisted intent.
		return nil, fmt.Errorf("slice job %d accepted but durable state is unconfirmed: %w", g.active, err)
	}
	return v, nil
}

const (
	defaultConcurrentRequests = 2
	maxConcurrentRequests     = 16
)

// concurrencyLimit parses MCP_MAX_CONCURRENT_REQUESTS. Every slot may hold a
// 64 MiB transfer in memory, so the range is bounded.
func concurrencyLimit(raw string) (int, error) {
	if raw == "" {
		return defaultConcurrentRequests, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > maxConcurrentRequests {
		return 0, fmt.Errorf("MCP_MAX_CONCURRENT_REQUESTS must be an integer between 1 and %d", maxConcurrentRequests)
	}
	return n, nil
}

const slotWait = 15 * time.Second

func protect(next http.Handler, token string) http.Handler {
	return protectWithLimit(next, token, defaultConcurrentRequests)
}

func protectWithLimit(next http.Handler, token string, limit int) http.Handler {
	return protectWithWait(next, token, limit, slotWait)
}

func protectWithWait(next http.Handler, token string, limit int, waitFor time.Duration) http.Handler {
	slots := make(chan struct{}, limit)
	waiters := make(chan struct{}, limit)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Header.Get("Origin") != "" {
			http.Error(w, "browser origin not allowed", http.StatusForbidden)
			return
		}
		bodyLimit := int64(1 << 20)
		if r.URL.Path == "/files" && r.Method == "POST" {
			bodyLimit = bambuddy.MaxFile
		}
		r.Body = http.MaxBytesReader(w, r.Body, bodyLimit)
		select {
		case slots <- struct{}{}:
		default:
			if !waitForRequestSlot(w, r, slots, waiters, waitFor) {
				return
			}
			defer func(body io.ReadCloser) {
				if err := body.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
					log.Printf("close queued request body: %v", err)
				}
			}(r.Body)
		}
		defer func() { <-slots }()
		next.ServeHTTP(w, r)
	})
}

func rejectQueuedRequest(w http.ResponseWriter, r *http.Request, message string, status int) {
	// Do not let net/http drain an unread HTTP/1 body before sending a rejection.
	if r.ProtoMajor == 1 {
		w.Header().Set("Connection", "close")
	}
	http.Error(w, message, status)
}

func requestBusy(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Retry-After", "1")
	rejectQueuedRequest(w, r, "busy", http.StatusTooManyRequests)
}

func waitForRequestSlot(w http.ResponseWriter, r *http.Request, slots, waiters chan struct{}, waitFor time.Duration) bool {
	select {
	case waiters <- struct{}{}:
		defer func() { <-waiters }()
	default:
		requestBusy(w, r)
		return false
	}
	deadline := time.Now().Add(waitFor)
	var body *os.File
	defer func() {
		if body != nil {
			if err := body.Close(); err != nil {
				log.Printf("close queued request spool: %v", err)
			}
		}
	}()
	if r.ContentLength != 0 {
		// Reading to EOF lets net/http monitor HTTP/1 disconnects while
		// queued. Spool to disk so waiting uploads do not consume transfer RAM.
		controller := http.NewResponseController(w)
		if err := controller.SetReadDeadline(deadline); err != nil {
			log.Printf("set queued request read deadline: %v", err)
			rejectQueuedRequest(w, r, "cannot monitor queued request body", http.StatusServiceUnavailable)
			return false
		}
		var err error
		body, err = os.CreateTemp("", "bambuddy-request-*")
		if err != nil {
			log.Printf("create queued request spool: %v", err)
			rejectQueuedRequest(w, r, "cannot buffer queued request body", http.StatusServiceUnavailable)
			return false
		}
		name := body.Name()
		defer func() {
			if err := os.Remove(name); err != nil {
				log.Printf("remove queued request spool: %v", err)
			}
		}()
		_, readErr := io.Copy(body, r.Body)
		if readErr != nil {
			var tooLarge *http.MaxBytesError
			var diskError *os.PathError
			switch {
			case errors.As(readErr, &tooLarge):
				rejectQueuedRequest(w, r, "request body too large", http.StatusRequestEntityTooLarge)
			case errors.Is(readErr, os.ErrDeadlineExceeded):
				requestBusy(w, r)
			case errors.As(readErr, &diskError):
				log.Printf("write queued request spool: %v", readErr)
				rejectQueuedRequest(w, r, "cannot buffer queued request body", http.StatusServiceUnavailable)
			default:
				log.Printf("buffer queued request body: %v", readErr)
				rejectQueuedRequest(w, r, "cannot buffer queued request body", http.StatusBadRequest)
			}
			return false
		}
		if err := controller.SetReadDeadline(time.Time{}); err != nil {
			log.Printf("clear queued request read deadline: %v", err)
			rejectQueuedRequest(w, r, "cannot monitor queued request body", http.StatusServiceUnavailable)
			return false
		}
		if _, err := body.Seek(0, io.SeekStart); err != nil {
			log.Printf("rewind queued request spool: %v", err)
			rejectQueuedRequest(w, r, "cannot buffer queued request body", http.StatusServiceUnavailable)
			return false
		}
	}
	if !time.Now().Before(deadline) {
		requestBusy(w, r)
		return false
	}
	wait := time.NewTimer(time.Until(deadline))
	defer wait.Stop()
	select {
	case <-r.Context().Done():
		return false
	default:
	}
	select {
	case slots <- struct{}{}:
		if body != nil {
			// Keep the spool open until the admitted handler has read it.
			r.Body = body
			body = nil
		}
		return true
	case <-wait.C:
		requestBusy(w, r)
		return false
	case <-r.Context().Done():
		return false
	}
}
