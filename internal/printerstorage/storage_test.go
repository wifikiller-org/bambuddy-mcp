package printerstorage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

func ptr[T any](v T) *T { return &v }

type fixture struct {
	mu       sync.Mutex
	status   string
	storage  string
	listings map[string]string
	requests []string
}

func newFixture(t *testing.T) (*Service, *fixture) {
	t.Helper()
	f := &fixture{status: `{"id":1,"connected":true,"state":"IDLE","sdcard":true,"access_code":"secret"}`,
		storage:  `{"used_bytes":123,"free_bytes":456,"total_bytes":999}`,
		listings: map[string]string{"/": `{"path":"/","files":[],"warnings":[]}`}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.requests = append(f.requests, r.Method+" "+r.URL.Path)
		if r.Method != http.MethodGet {
			t.Errorf("forbidden write: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(500)
			return
		}
		switch r.URL.Path {
		case "/api/v1/printers/1":
			fmt.Fprint(w, `{"id":1,"model":"A1","access_code":"secret","password":"secret"}`)
		case "/api/v1/printers/1/status":
			fmt.Fprint(w, f.status)
		case "/api/v1/printers/1/storage":
			fmt.Fprint(w, f.storage)
		case "/api/v1/printers/1/files":
			body, ok := f.listings[r.URL.Query().Get("path")]
			if !ok {
				t.Errorf("unexpected directory %q", r.URL.Query().Get("path"))
				http.NotFound(w, r)
				return
			}
			fmt.Fprint(w, body)
		default:
			t.Errorf("unexpected endpoint: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	service := New(bambuddy.New(server.URL, "private-key"))
	service.now = func() time.Time { return time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC) }
	return service, f
}

func requireCode(t *testing.T, err error, code string) {
	t.Helper()
	var got *Error
	if !errors.As(err, &got) || got.Code != code {
		t.Fatalf("want %s, got %v", code, err)
	}
}

func listing(dir string, entries ...map[string]any) string {
	if entries == nil {
		entries = []map[string]any{}
	}
	raw, err := json.Marshal(map[string]any{"path": dir, "files": entries, "warnings": []string{}})
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func entry(name string, size int64, mtime string) map[string]any {
	return map[string]any{"name": name, "path": "/" + name, "size": size, "mtime": mtime, "is_directory": false}
}

func TestStorageCapacityEvidence(t *testing.T) {
	s, _ := newFixture(t)
	out, err := s.Storage(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if out.Model == nil || *out.Model != "A1" || out.TotalBytes != nil || out.UsedBytes != nil ||
		out.UtilizationPercent != nil || out.SDCardAvailable != nil || *out.FreeBytes != 456 ||
		*out.UpstreamListedFileBytes != 123 || out.CapacityState != "free_bytes_only" || out.QueriedAt.IsZero() {
		t.Fatalf("incorrect evidence: %+v", out)
	}
	data, _ := json.Marshal(out)
	if strings.Contains(string(data), "secret") || strings.Contains(string(data), "private-key") {
		t.Fatal("credentials in output")
	}
}

func TestStorageUnavailableValues(t *testing.T) {
	for _, tc := range []struct {
		name, status, storage string
		requestStorage        bool
	}{
		{"missing SD", `{"id":1,"connected":true,"state":"IDLE","sdcard":false}`, `{}`, false},
		{"offline", `{"id":1,"connected":false,"state":"IDLE","sdcard":true}`, `{}`, false},
		{"no capacity", `{"id":1,"connected":true}`, `{"used_bytes":0,"free_bytes":null}`, true},
		{"empty response", `{"id":1,"connected":true}`, `null`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f := newFixture(t)
			f.status, f.storage = tc.status, tc.storage
			out, err := s.Storage(context.Background(), 1)
			if err != nil || out.TotalBytes != nil || out.UsedBytes != nil || out.FreeBytes != nil || out.SDCardAvailable != nil {
				t.Fatalf("fabricated storage: %+v %v", out, err)
			}
			if slices.Contains(f.requests, "GET /api/v1/printers/1/storage") != tc.requestStorage {
				t.Fatalf("wrong storage probe: %v", f.requests)
			}
		})
	}
}

func TestStorageMalformedCapacity(t *testing.T) {
	for _, body := range []string{`{"free_bytes":-1}`, `{"used_bytes":-1}`, `{"free_bytes":"secret"}`, `{"used_bytes":1.5}`} {
		s, f := newFixture(t)
		f.storage = body
		if _, err := s.Storage(context.Background(), 1); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("accepted malformed capacity or leaked value: %v", err)
		}
	}
}

func TestStatusValidation(t *testing.T) {
	for _, tc := range []struct{ status, code string }{
		{`{"id":1}`, "invalid_printer_status"},
		{`{"id":2,"connected":true}`, "invalid_printer_status"},
		{`{"id":1,"connected":false}`, "printer_offline"},
	} {
		s, f := newFixture(t)
		f.status = tc.status
		_, err := s.List(context.Background(), ListOptions{PrinterID: 1})
		requireCode(t, err, tc.code)
		if slices.Contains(f.requests, "GET /api/v1/printers/1/files") {
			t.Fatal("queried files after invalid/offline status")
		}
	}
	s, f := newFixture(t)
	_, err := s.Storage(context.Background(), 0)
	requireCode(t, err, "invalid_printer_id")
	if len(f.requests) != 0 {
		t.Fatal("invalid ID sent upstream")
	}
}

func TestListClassificationPaginationAndSorting(t *testing.T) {
	s, f := newFixture(t)
	f.listings["/"] = listing("/",
		entry("z.gcode.3mf", 10, "2024-01-01T00:00:00"),
		entry("a.gcode.3mf", 30, "2025-01-01T00:00:00Z"),
		entry("c.gcode.3mf", 20, "2025-02-01T00:00:00Z"),
		entry("unknown.data", 999, ""))
	first, err := s.List(context.Background(), ListOptions{PrinterID: 1, FileType: "gcode.3mf", Limit: 2, SortBy: "size", Descending: true})
	if err != nil || len(first.Files) != 2 || first.Files[0].Name != "a.gcode.3mf" || first.TotalMatching != 3 ||
		first.NextOffset == nil || *first.NextOffset != 2 {
		t.Fatalf("first page: %+v %v", first, err)
	}
	last, err := s.List(context.Background(), ListOptions{PrinterID: 1, FileType: "gcode.3mf", Limit: 2, Offset: 2, SortBy: "size", Descending: true})
	if err != nil || len(last.Files) != 1 || last.Files[0].Name != "z.gcode.3mf" || last.NextOffset != nil {
		t.Fatalf("last page: %+v %v", last, err)
	}
	for _, field := range []string{"name", "modified"} {
		out, err := s.List(context.Background(), ListOptions{PrinterID: 1, SortBy: field})
		if err != nil {
			t.Fatal(err)
		}
		want := "a.gcode.3mf"
		if field == "modified" {
			want = "z.gcode.3mf"
		}
		if out.Files[0].Name != want {
			t.Fatalf("sort %s: %v", field, out.Files)
		}
	}
	empty, err := s.List(context.Background(), ListOptions{PrinterID: 1, Offset: 2000})
	if err != nil || len(empty.Files) != 0 || empty.TotalMatching != 4 {
		t.Fatalf("end page: %+v %v", empty, err)
	}
}

func TestCategoryHintsAlwaysProtected(t *testing.T) {
	cases := map[string]string{
		"/cache/a.gcode.3mf": "print_file", "/root.gcode": "print_file",
		"/cache/work.tmp": "cache", "/model/user.gcode.3mf": "user_model", "/user.3mf": "user_model",
		"/timelapse/a.mp4": "timelapse", "/ipcam/a.avi": "camera_recording",
		"/logs/a.log": "diagnostic_log", "/diagnostic.log": "diagnostic_log", "/system/state": "system",
		"/firmware/new.bin": "firmware", "/upgrade.bin": "firmware", "/mystery": "unknown", "/timelapse/a.data": "unknown",
	}
	for p, want := range cases {
		if got := category(p, false); got != want {
			t.Errorf("%s: %s, want %s", p, got, want)
		}
	}
	s, f := newFixture(t)
	f.listings["/"] = listing("/", entry("unknown.data", 12, ""), entry("user.gcode.3mf", 34, "2020-01-01T00:00:00Z"))
	out, err := s.List(context.Background(), ListOptions{PrinterID: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range out.Files {
		if !file.Protected || file.ModificationReliable || len(file.ProtectionReasons) < 3 {
			t.Fatalf("file not protected: %+v", file)
		}
	}
}

func TestTraversalAndListParameterValidation(t *testing.T) {
	for _, directory := range []string{"/../cache", "/cache/../", "/%2e%2e", "/cache\\a", "/a\nb", "cache", "//cache", "/cache/.", "/cache/", "/a//b"} {
		s, f := newFixture(t)
		_, err := s.List(context.Background(), ListOptions{PrinterID: 1, Directory: directory})
		requireCode(t, err, "invalid_list_parameters")
		if len(f.requests) != 0 {
			t.Fatal("invalid path reached upstream")
		}
	}
	for _, o := range []ListOptions{
		{Limit: -1}, {Limit: 201}, {Offset: -1}, {Offset: 2001}, {SortBy: "random"},
		{FileType: "../"}, {MaxDepth: 4, Recursive: true}, {MaxDepth: -1}, {MaxDepth: 1},
	} {
		o.PrinterID = 1
		if _, err := o.normalized(); err == nil {
			t.Fatalf("accepted invalid parameters: %+v", o)
		}
	}
}

func TestMalformedAndFailedDirectoryResponses(t *testing.T) {
	for _, body := range []string{
		`{}`, `null`, `{"path":"/","files":[]}`, `{"path":"/","files":null,"warnings":[]}`,
		`{"path":"/","files":[],"warnings":["listing_timed_out"]}`,
		`{"path":"/","files":[],"warnings":["printer_unavailable"]}`,
		`{"path":"/","files":[],"warnings":["secret"]}`,
		`{"path":"/other","files":[],"warnings":[]}`,
		listing("/", entry("../file.gcode", 1, "")),
		listing("/", entry("a\\b.gcode", 1, "")),
		listing("/", entry("%2e%2e", 1, "")),
		listing("/", entry("x.gcode", -1, "")),
		listing("/", entry("x", 1, ""), entry("x", 2, "")),
		`{"path":"/","files":[{"name":"x","path":"/elsewhere/x","is_directory":false}],"warnings":[]}`,
		`{"path":"/","files":[{"name":"x","path":"/x"}],"warnings":[]}`,
	} {
		s, f := newFixture(t)
		f.listings["/"] = body
		if _, err := s.List(context.Background(), ListOptions{PrinterID: 1}); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("accepted invalid/failed listing or leaked body: %s: %v", body, err)
		}
	}
}

func TestRecursiveBoundaries(t *testing.T) {
	s, f := newFixture(t)
	f.listings["/"] = listing("/", map[string]any{"name": "cache", "path": "/cache", "size": 0, "is_directory": true})
	f.listings["/cache"] = listing("/cache", map[string]any{"name": "deep", "path": "/cache/deep", "size": 0, "is_directory": true},
		map[string]any{"name": "a.gcode", "path": "/cache/a.gcode", "size": 50, "is_directory": false})
	out, err := s.List(context.Background(), ListOptions{PrinterID: 1, Recursive: true, MaxDepth: 1})
	if err != nil || out.Complete || out.ScannedDirectories != 2 || out.ScannedEntries != 3 {
		t.Fatalf("bounded recursion: %+v %v", out, err)
	}
	analysis, err := s.Analyze(context.Background(), ListOptions{PrinterID: 1, Recursive: true}, Policy{7, 5})
	if err != nil || analysis.FileCount != 1 || analysis.ListedBytes != 50 || analysis.ByDirectory["/cache"].ListedBytes != 50 || analysis.Complete {
		t.Fatalf("bounded analysis: %+v %v", analysis, err)
	}
}

func TestScanResourceLimits(t *testing.T) {
	for _, tc := range []struct {
		name  string
		count int
		dirs  bool
	}{
		{"entries", maxEntries + 1, false},
		{"directories", maxDirectories, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f := newFixture(t)
			entries := make([]map[string]any, tc.count)
			for i := range entries {
				name := fmt.Sprintf("file%d", i)
				entries[i] = entry(name, 0, "")
				entries[i]["is_directory"] = tc.dirs
			}
			f.listings["/"] = listing("/", entries...)
			_, err := s.List(context.Background(), ListOptions{PrinterID: 1, Recursive: tc.dirs})
			requireCode(t, err, "entry_or_directory_scan_limit_exceeded")
		})
	}
}

func TestAnalysisUnknownSizesAndOverflow(t *testing.T) {
	s, f := newFixture(t)
	unknown := entry("b.gcode", 0, "")
	delete(unknown, "size")
	f.listings["/"] = listing("/", entry("a.gcode", 100, "2020-01-01T00:00:00Z"), unknown)
	a, err := s.Analyze(context.Background(), ListOptions{PrinterID: 1}, Policy{7, 5})
	if err != nil || a.FileCount != 2 || a.UnknownSizeCount != 1 || a.ListedBytes != 100 ||
		len(a.ProtectedFiles) != 2 || len(a.PotentiallyDeletable) != 0 || a.EstimatedReclaimableBytes != 0 ||
		a.CleanupCapability != "unsupported" || a.LargestFiles[0].Name != "a.gcode" {
		t.Fatalf("analysis: %+v %v", a, err)
	}
	f.listings["/"] = listing("/", entry("a", math.MaxInt64, ""), entry("b", 1, ""))
	_, err = s.Analyze(context.Background(), ListOptions{PrinterID: 1}, Policy{7, 5})
	requireCode(t, err, "file_size_sum_overflow")
}

func TestRetentionCumulativeRulesAndTies(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	files := []File{}
	for i, days := range []int{1, 2, 8, 9, 10, 10, 11} {
		modified := now.Add(-time.Duration(days) * 24 * time.Hour)
		files = append(files, File{Path: fmt.Sprint(i), Category: "print_file", ModificationReliable: true, modified: &modified})
	}
	reasons := retentionReasons(files, Policy{7, 5}, now)
	for i := 0; i < 6; i++ {
		if !slices.Contains(reasons[fmt.Sprint(i)], "retained_latest") {
			t.Fatalf("latest/tied file %d not retained: %v", i, reasons)
		}
	}
	if !slices.Contains(reasons["0"], "minimum_age_not_exceeded") || len(reasons["6"]) != 0 {
		t.Fatalf("incorrect cumulative retention: %v", reasons)
	}
	atBoundary := now.Add(-7 * 24 * time.Hour)
	files[6].modified = &atBoundary
	reasons = retentionReasons(files, Policy{7, 1}, now)
	if !slices.Contains(reasons["6"], "minimum_age_not_exceeded") {
		t.Fatal("exact age boundary must remain protected")
	}
	files[0].ModificationReliable = false
	files[1].modified = nil
	future := now.Add(time.Hour)
	files[2].modified = &future
	reasons = retentionReasons(files, Policy{7, 1}, now)
	for _, index := range []string{"0", "1", "2"} {
		if !slices.Contains(reasons[index], "reliable_modification_time_unavailable") {
			t.Fatalf("missing/unreliable/future time accepted: %v", reasons)
		}
	}
	if !slices.Contains(reasons["5"], "latest_order_unverifiable") {
		t.Fatal("unknown times must block reliable latest ordering")
	}
}

func TestRetentionBounds(t *testing.T) {
	for _, tc := range []struct{ age, keep int }{{1, 1}, {3650, 1000}, {7, 5}} {
		if _, err := NewPolicy(&tc.age, &tc.keep); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ age, keep int }{{0, 5}, {-1, 5}, {3651, 5}, {7, 0}, {7, -1}, {7, 1001}} {
		_, err := NewPolicy(&tc.age, &tc.keep)
		requireCode(t, err, "invalid_retention_parameters")
	}
	p, err := NewPolicy(nil, nil)
	if err != nil || p.MinAgeDays != 7 || p.KeepLatest != 5 {
		t.Fatalf("defaults: %+v %v", p, err)
	}
}

type failingReader struct{ err error }

func (r failingReader) DecodeJSON(context.Context, string, string, any, any) error { return r.err }

func TestErrorsRedactCredentialsAndDetectCapabilities(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code string
	}{
		{errors.New("ftps://bblp:secret@printer:990 private-key"), "upstream_transport_or_response_error"},
		{&bambuddy.HTTPError{Method: "GET", Path: "/secret", Status: 403}, "permission_denied"},
		{&bambuddy.HTTPError{Method: "GET", Path: "/secret", Status: 404}, "endpoint_unavailable"},
		{&bambuddy.HTTPError{Method: "GET", Path: "/secret", Status: 501}, "endpoint_unavailable"},
	} {
		s := New(failingReader{tc.err})
		_, err := s.Storage(context.Background(), 1)
		requireCode(t, err, tc.code)
		if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "private-key") {
			t.Fatalf("credential leaked: %v", err)
		}
	}
	s := New(failingReader{context.Canceled})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := s.List(ctx, ListOptions{PrinterID: 1})
	requireCode(t, err, "query_cancelled_or_timed_out")
}

func TestUpstreamStorageAndFileEndpointFailures(t *testing.T) {
	for _, status := range []int{403, 404, 500, 501} {
		for _, files := range []bool{false, true} {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Errorf("unexpected method %s", r.Method)
				}
				switch r.URL.Path {
				case "/api/v1/printers/1":
					fmt.Fprint(w, `{"id":1,"model":"unverified-firmware-model"}`)
				case "/api/v1/printers/1/status":
					fmt.Fprint(w, `{"id":1,"connected":true,"sdcard":true}`)
				default:
					http.Error(w, "ftps://bblp:secret@printer:990", status)
				}
			}))
			service := New(bambuddy.New(server.URL, "private-key"))
			var err error
			if files {
				_, err = service.List(context.Background(), ListOptions{PrinterID: 1})
			} else {
				_, err = service.Storage(context.Background(), 1)
			}
			server.Close()
			want := "upstream_http_error"
			switch status {
			case 403:
				want = "permission_denied"
			case 404, 501:
				want = "endpoint_unavailable"
			}
			requireCode(t, err, want)
			if strings.Contains(err.Error(), "secret") {
				t.Fatal("upstream FTPS error leaked")
			}
		}
	}
}
