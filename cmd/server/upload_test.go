package main

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
	"github.com/wifikiller-org/bambuddy-mcp/internal/testfixtures"
)

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestServeUploadValidatesBeforeWriting(t *testing.T) {
	data := projectFixture(t, nil)
	var mu sync.Mutex
	var stored []byte
	var calls, uploads atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		mu.Lock()
		defer mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/library/files":
			fmt.Fprint(w, `[]`)
		case "POST /api/v1/library/files":
			uploads.Add(1)
			file, _, err := r.FormFile("file")
			if err != nil {
				http.Error(w, "missing file", 400)
				return
			}
			defer file.Close()
			stored, _ = io.ReadAll(file)
			fmt.Fprint(w, `{"id":2,"filename":"part.3mf"}`)
		case "GET /api/v1/library/files/2":
			fmt.Fprint(w, `{"id":2,"filename":"part.3mf","folder_id":null}`)
		case "GET /api/v1/library/files/2/download":
			w.Write(stored)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	c := bambuddy.New(upstream.URL, "test")
	mux := http.NewServeMux()
	mux.HandleFunc("POST /files", func(w http.ResponseWriter, r *http.Request) { serveUpload(c, w, r) })
	handler := protect(mux, "token")
	post := func(query string, body io.Reader) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/files?"+query, body)
		r.Header.Set("Authorization", "Bearer token")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	noModel := testfixtures.Zip(map[string]string{"[Content_Types].xml": "<Types/>"})
	for _, tc := range []struct {
		name, query string
		body        io.Reader
		want        int
	}{
		{"missing name", "", bytes.NewReader(data), 400},
		{"path separator", "name=..%2Fpart.3mf", bytes.NewReader(data), 400},
		{"wrong extension", "name=part.stl", bytes.NewReader(data), 400},
		{"bad folder", "name=part.3mf&folder_id=0", bytes.NewReader(data), 400},
		{"malformed digest", "name=part.3mf&expected_sha256=abc", bytes.NewReader(data), 400},
		{"digest mismatch", "name=part.3mf&expected_sha256=" + strings.Repeat("0", 64), bytes.NewReader(data), 400},
		{"not a 3MF", "name=part.3mf", strings.NewReader("plain"), 400},
		{"missing model", "name=part.3mf", bytes.NewReader(noModel), 400},
		{"too large", "name=part.3mf", io.LimitReader(zeroReader{}, bambuddy.MaxFile+1), 413},
	} {
		if w := post(tc.query, tc.body); w.Code != tc.want {
			t.Errorf("%s: got %d want %d (%s)", tc.name, w.Code, tc.want, w.Body.String())
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("rejected uploads reached BamBuddy %d times", calls.Load())
	}
	sum := digest(data)
	w := post("name=part.3mf&expected_sha256="+strings.ToUpper(sum), bytes.NewReader(data))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"sha256":"`+sum+`"`) || !strings.Contains(w.Body.String(), `"verified":true`) {
		t.Fatalf("upload: %d %s", w.Code, w.Body.String())
	}
	if uploads.Load() != 1 || !bytes.Equal(stored, data) {
		t.Fatalf("uploads %d, bytes preserved %v", uploads.Load(), bytes.Equal(stored, data))
	}
}

func TestConcurrencyLimit(t *testing.T) {
	for raw, want := range map[string]int{"": 2, "1": 1, "4": 4, "16": 16} {
		if got, err := concurrencyLimit(raw); err != nil || got != want {
			t.Errorf("%q: got %d, %v", raw, got, err)
		}
	}
	for _, raw := range []string{"0", "17", "-1", "x", "2.5"} {
		if _, err := concurrencyLimit(raw); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
	release := make(chan struct{})
	var entered sync.WaitGroup
	h := protectWithLimit(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entered.Done()
		<-release
		w.WriteHeader(204)
	}), "secret", 3)
	request := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/mcp", nil)
		r.Header.Set("Authorization", "Bearer secret")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	entered.Add(3)
	var done sync.WaitGroup
	codes := make(chan int, 3)
	for range 3 {
		done.Add(1)
		go func() { defer done.Done(); codes <- request().Code }()
	}
	entered.Wait()
	prev := slotWait
	slotWait = 20 * time.Millisecond
	t.Cleanup(func() { slotWait = prev })
	if w := request(); w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "1" {
		t.Errorf("request above limit: got %d, Retry-After %q", w.Code, w.Header().Get("Retry-After"))
	}
	// A burst request waits for a slot instead of failing immediately.
	slotWait = 5 * time.Second
	entered.Add(1)
	queued := make(chan int, 1)
	go func() { queued <- request().Code }()
	time.Sleep(20 * time.Millisecond)
	close(release)
	if code := <-queued; code != 204 {
		t.Errorf("queued request: got %d", code)
	}
	done.Wait()
	close(codes)
	for code := range codes {
		if code != 204 {
			t.Errorf("request within limit: got %d", code)
		}
	}
}
