package main

import (
	"context"
	"crypto/subtle"
	"fmt"
	"net/http"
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
	jobCreatedAt  string
	validation    *sliceValidationPlan
}

func (g *sliceGate) submit(ctx context.Context, c *bambuddy.Client, source int, input any, folder *int, plans ...*sliceValidationPlan) (any, error) {
	return g.submitWithNaming(ctx, c, source, input, folder, sliceNaming{}, plans...)
}

func (g *sliceGate) submitWithNaming(ctx context.Context, c *bambuddy.Client, source int, input any, folder *int, naming sliceNaming, plans ...*sliceValidationPlan) (any, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	named := naming.filename != "" || naming.strategy != ""
	if named && g.statePath == "" {
		return nil, fmt.Errorf("named slice output requires MCP_SLICE_STATE_FILE")
	}
	if folder != nil && *folder < 1 {
		return nil, fmt.Errorf("positive destination folder ID required")
	}
	if g.uncertain {
		return nil, fmt.Errorf("previous submission outcome unknown for source file %d; reconcile in BamBuddy before clearing the slice guard", g.pendingSource)
	}
	if g.active > 0 {
		if g.placement != nil {
			return nil, fmt.Errorf("poll slice job %d to resolve its folder placement before submitting another job", g.active)
		}
		v, e := c.JSON(ctx, "GET", fmt.Sprintf("/slice-jobs/%d", g.active), nil)
		if e != nil {
			return nil, fmt.Errorf("cannot verify previous job: %w", e)
		}
		m, ok := v.(map[string]any)
		if !ok || (g.jobCreatedAt != "" && m["created_at"] != g.jobCreatedAt) {
			return nil, fmt.Errorf("previous job identity could not be verified; reconcile in BamBuddy")
		}
		status, _ := m["status"].(string)
		if status != "completed" && status != "failed" {
			return nil, fmt.Errorf("slice job %d still outstanding", g.active)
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

// slotWait bounds how long a request waits for a free concurrency slot. It
// stays well below the 120 s write timeout.
var slotWait = 15 * time.Second

func protect(next http.Handler, token string) http.Handler {
	return protectWithLimit(next, token, defaultConcurrentRequests)
}

func protectWithLimit(next http.Handler, token string, limit int) http.Handler {
	slots := make(chan struct{}, limit)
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
		// Short bursts (e.g. a client refreshing its tool list) queue briefly
		// instead of failing; only sustained saturation returns 429.
		wait := time.NewTimer(slotWait)
		select {
		case slots <- struct{}{}:
			wait.Stop()
			defer func() { <-slots }()
		case <-wait.C:
			w.Header().Set("Retry-After", "1")
			http.Error(w, "busy", http.StatusTooManyRequests)
			return
		case <-r.Context().Done():
			wait.Stop()
			return
		}
		bodyLimit := int64(1 << 20)
		if r.URL.Path == "/files" && r.Method == "POST" {
			bodyLimit = bambuddy.MaxFile
		}
		r.Body = http.MaxBytesReader(w, r.Body, bodyLimit)
		next.ServeHTTP(w, r)
	})
}
