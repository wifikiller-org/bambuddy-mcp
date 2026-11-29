package main

import (
	"context"
	"crypto/subtle"
	"fmt"
	"net/http"
	"sync"

	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

// A single outstanding MCP slice job per process. Fail closed on ambiguous
// submissions or lost job state; an operator must investigate before restart.
// This does not restrict jobs submitted directly to BamBuddy.
type sliceGate struct {
	mu            sync.Mutex
	active        int
	uncertain     bool
	placement     *slicePlacement
	lastPlacement *slicePlacement
}

func (g *sliceGate) submit(ctx context.Context, c *bambuddy.Client, source int, input any, folder *int) (any, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.uncertain {
		return nil, fmt.Errorf("previous submission outcome unknown; inspect BamBuddy before restarting MCP")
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
		if !ok {
			return nil, fmt.Errorf("invalid job status")
		}
		status, _ := m["status"].(string)
		if status != "completed" && status != "failed" {
			return nil, fmt.Errorf("slice job %d still outstanding", g.active)
		}
		g.active = 0
	}
	var placement *slicePlacement
	if folder != nil {
		// Keep the gate-before-library lock order used by result placement.
		libraryWrites.Lock()
		defer libraryWrites.Unlock()
		var err error
		placement, err = planSlicePlacement(ctx, c, source, *folder)
		if err != nil {
			return nil, err
		}
	}
	g.uncertain = true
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
	g.active = int(id)
	g.uncertain = false
	g.placement = placement
	if placement != nil {
		placement.job = g.active
		m["target_folder_id"] = placement.target
	}
	return v, nil
}

func protect(next http.Handler, token string) http.Handler {
	slots := make(chan struct{}, 2)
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
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			http.Error(w, "busy", http.StatusTooManyRequests)
			return
		}
		limit := int64(1 << 20)
		if r.URL.Path == "/files" && r.Method == "POST" {
			limit = bambuddy.MaxFile
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		next.ServeHTTP(w, r)
	})
}
