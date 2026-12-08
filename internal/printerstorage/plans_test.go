package printerstorage

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDryRunEmptyExactPlanAndExecuteRefusal(t *testing.T) {
	s, f := newFixture(t)
	f.listings["/"] = listing("/", entry("old.gcode.3mf", 100, "2020-01-01T00:00:00Z"))
	plan, err := s.DryRun(context.Background(), ListOptions{PrinterID: 1}, Policy{7, 5})
	if err != nil || len(plan.ID) != 64 || plan.PrinterID != 1 || len(plan.Files) != 0 || len(plan.ExcludedFiles) != 1 ||
		plan.ExecutionSupported || plan.Status != "blocked_unsupported" || plan.ExpectedReclaimableBytes != 0 ||
		plan.ExpiresAt.Sub(plan.CreatedAt) != 15*time.Minute {
		t.Fatalf("unsafe dry-run: %+v %v", plan, err)
	}
	reads := len(f.requests)
	// Altering the returned plan cannot insert a path into the server's authorization state.
	plan.Files = append(plan.Files, File{Path: "/old.gcode.3mf"})
	requireCode(t, s.Execute(context.Background(), 1, plan.ID), "cleanup_execution_unsupported")
	requireCode(t, s.Execute(context.Background(), 1, plan.ID), "cleanup_plan_already_used")
	if len(f.requests) != reads {
		t.Fatal("unsupported execution must not access the printer or any write endpoint")
	}
}

func TestInvalidExpiredWrongPrinterAndRestartedPlans(t *testing.T) {
	s, _ := newFixture(t)
	plan, err := s.DryRun(context.Background(), ListOptions{PrinterID: 1}, Policy{7, 5})
	if err != nil {
		t.Fatal(err)
	}
	requireCode(t, s.Execute(context.Background(), 1, ""), "invalid_cleanup_plan")
	requireCode(t, s.Execute(context.Background(), 1, strings.Repeat("x", 64)), "invalid_cleanup_plan")
	requireCode(t, s.Execute(context.Background(), 1, strings.Repeat("0", 64)), "unknown_cleanup_plan")
	requireCode(t, s.Execute(context.Background(), 2, plan.ID), "cleanup_plan_printer_mismatch")
	restarted := New(s.reader)
	requireCode(t, restarted.Execute(context.Background(), 1, plan.ID), "unknown_cleanup_plan")
	s.now = func() time.Time { return plan.ExpiresAt }
	requireCode(t, s.Execute(context.Background(), 1, plan.ID), "cleanup_plan_expired")
}

func TestConcurrentExecuteHasOneConsumedAuthorization(t *testing.T) {
	s, f := newFixture(t)
	plan, err := s.DryRun(context.Background(), ListOptions{PrinterID: 1}, Policy{7, 5})
	if err != nil {
		t.Fatal(err)
	}
	reads := len(f.requests)
	results := make(chan error, 20)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() { results <- s.Execute(context.Background(), 1, plan.ID) })
	}
	wg.Wait()
	close(results)
	refusals, used := 0, 0
	for err := range results {
		switch err.(*Error).Code {
		case "cleanup_execution_unsupported":
			refusals++
		case "cleanup_plan_already_used":
			used++
		default:
			t.Fatal(err)
		}
	}
	if refusals != 1 || used != 19 || len(f.requests) != reads {
		t.Fatalf("concurrent authorization: refused %d reused %d", refusals, used)
	}
}

func TestExecuteRemainsBlockedAfterEveryRelevantChange(t *testing.T) {
	for _, status := range []string{
		`{"id":1,"connected":false}`,
		`{"id":1,"connected":true,"state":"RUNNING"}`,
		`{"id":1,"connected":true,"state":"PAUSE"}`,
		`{"id":1,"connected":true,"state":"UNKNOWN"}`,
		`{"id":1,"connected":true,"state":"IDLE","last_ams_update":1}`,
		`{"id":1,"connected":true,"state":"IDLE","pending_jobs":[{"filename":"old.gcode"}]}`,
		`{"id":1,"connected":true,"state":"IDLE","firmware":"unsupported"}`,
	} {
		s, f := newFixture(t)
		plan, err := s.DryRun(context.Background(), ListOptions{PrinterID: 1}, Policy{7, 5})
		if err != nil {
			t.Fatal(err)
		}
		f.status = status
		// Metadata changes, connection failures and partial deletes are unreachable:
		// execution never issues even the first DELETE.
		f.listings["/"] = `{"path":"/","files":[],"warnings":["printer_unavailable"]}`
		f.storage = `secret malformed`
		reads := len(f.requests)
		requireCode(t, s.Execute(context.Background(), 1, plan.ID), "cleanup_execution_unsupported")
		if len(f.requests) != reads {
			t.Fatal("unsafe execution reached upstream")
		}
	}
}

func TestReadOnlyBusyAndUnknownStatesNeverAuthorize(t *testing.T) {
	for _, state := range []string{`"RUNNING"`, `"PAUSE"`, `"UNKNOWN"`, `null`, `"IDLE"`} {
		s, f := newFixture(t)
		f.status = `{"id":1,"connected":true,"state":` + state + `,"sdcard":true,"last_ams_update":1}`
		plan, err := s.DryRun(context.Background(), ListOptions{PrinterID: 1}, Policy{7, 5})
		if err != nil || plan.ExecutionSupported || plan.PrinterStatus.StatusFreshness != "unverified" {
			t.Fatalf("read-only state handling: %+v %v", plan, err)
		}
		requireCode(t, s.Execute(context.Background(), 1, plan.ID), "cleanup_execution_unsupported")
	}
}

func TestPlanCapacityExpirationAndCancellation(t *testing.T) {
	s, _ := newFixture(t)
	for range maxPlans {
		if _, err := s.DryRun(context.Background(), ListOptions{PrinterID: 1}, Policy{7, 5}); err != nil {
			t.Fatal(err)
		}
	}
	_, err := s.DryRun(context.Background(), ListOptions{PrinterID: 1}, Policy{7, 5})
	requireCode(t, err, "plan_capacity_reached")
	next := s.now().Add(planTTL)
	s.now = func() time.Time { return next }
	plan, err := s.DryRun(context.Background(), ListOptions{PrinterID: 1}, Policy{7, 5})
	if err != nil || len(s.plans) != 1 {
		t.Fatalf("expired plans not pruned: %v %d", err, len(s.plans))
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	requireCode(t, s.Execute(ctx, 1, plan.ID), "query_cancelled_or_timed_out")
	requireCode(t, s.Execute(context.Background(), 1, plan.ID), "cleanup_execution_unsupported")
}
