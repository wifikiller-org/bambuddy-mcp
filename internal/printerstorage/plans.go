package printerstorage

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"time"
)

const (
	planTTL  = 15 * time.Minute
	maxPlans = 32
)

type Plan struct {
	ID                       string    `json:"cleanup_plan_id"`
	PrinterID                int       `json:"printer_id"`
	CreatedAt                time.Time `json:"created_at"`
	ExpiresAt                time.Time `json:"expires_at"`
	ValiditySeconds          int       `json:"validity_seconds"`
	Policy                   Policy    `json:"retention"`
	Files                    []File    `json:"files"`
	ExpectedReclaimableBytes int64     `json:"expected_reclaimable_bytes"`
	ExcludedFiles            []File    `json:"excluded_files"`
	PrinterStatus            Printer   `json:"printer_status"`
	ExecutionSupported       bool      `json:"execution_supported"`
	Status                   string    `json:"status"`
	Limitations              []string  `json:"limitations"`
}

type storedPlan struct {
	printerID int
	expires   time.Time
	used      bool
}

func (s *Service) DryRun(ctx context.Context, options ListOptions, policy Policy) (Plan, error) {
	analysis, err := s.Analyze(ctx, options, policy)
	if err != nil {
		return Plan{}, err
	}
	var id [32]byte
	if _, err := rand.Read(id[:]); err != nil {
		return Plan{}, &Error{Code: "plan_id_generation_failed"}
	}
	now := s.now().UTC()
	out := Plan{ID: hex.EncodeToString(id[:]), PrinterID: options.PrinterID, CreatedAt: now, ExpiresAt: now.Add(planTTL),
		ValiditySeconds: int(planTTL.Seconds()), Policy: policy, Files: []File{}, ExcludedFiles: analysis.ProtectedFiles,
		PrinterStatus: analysis.Printer, Status: "blocked_unsupported", Limitations: analysis.Limitations}
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, plan := range s.plans {
		if !now.Before(plan.expires) {
			delete(s.plans, id)
		}
	}
	if len(s.plans) >= maxPlans {
		return Plan{}, &Error{Code: "plan_capacity_reached"}
	}
	s.plans[out.ID] = &storedPlan{printerID: out.PrinterID, expires: out.ExpiresAt}
	return out, nil
}

// Execute refuses even a valid plan. Polling idle state before an unguarded DELETE
// cannot close the race with a scheduled or externally initiated print.
func (s *Service) Execute(ctx context.Context, printerID int, planID string) error {
	if ctx.Err() != nil {
		return &Error{Code: "query_cancelled_or_timed_out"}
	}
	if printerID < 1 || printerID > 2147483647 || len(planID) != 64 {
		return &Error{Code: "invalid_cleanup_plan"}
	}
	if _, err := hex.DecodeString(planID); err != nil {
		return &Error{Code: "invalid_cleanup_plan"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	plan := s.plans[planID]
	if plan == nil {
		return &Error{Code: "unknown_cleanup_plan"}
	}
	if plan.printerID != printerID {
		return &Error{Code: "cleanup_plan_printer_mismatch"}
	}
	if !s.now().Before(plan.expires) {
		return &Error{Code: "cleanup_plan_expired"}
	}
	if plan.used {
		return &Error{Code: "cleanup_plan_already_used"}
	}
	plan.used = true
	return &Error{Code: "cleanup_execution_unsupported"}
}
