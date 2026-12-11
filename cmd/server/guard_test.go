package main

import (
	"context"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestProtect(t *testing.T) {
	h := protect(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }), "secret")
	for _, tc := range []struct {
		auth, origin string
		want         int
	}{{"", "", 401}, {"Bearer wrong", "", 401}, {"Bearer secret", "https://other.example", 403}, {"Bearer secret", "", 204}} {
		r := httptest.NewRequest("POST", "/mcp", nil)
		r.Header.Set("Authorization", tc.auth)
		r.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("got %d want %d", w.Code, tc.want)
		}
	}
}
func TestSliceGate(t *testing.T) {
	var completed atomic.Bool
	var posts atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			posts.Add(1)
			w.Write([]byte(`{"job_id":7}`))
			return
		}
		status := "running"
		if completed.Load() {
			status = "completed"
		}
		w.Write([]byte(`{"status":"` + status + `"}`))
	}))
	defer s.Close()
	g := &sliceGate{}
	c := bambuddy.New(s.URL, "key")
	ctx := context.Background()
	if _, e := g.submit(ctx, c, 1, nil, nil); e != nil {
		t.Fatal(e)
	}
	if _, e := g.submit(ctx, c, 1, nil, nil); e == nil {
		t.Fatal("accepted overlapping job")
	}
	completed.Store(true)
	if _, e := g.submit(ctx, c, 1, nil, nil); e != nil {
		t.Fatal(e)
	}
	if posts.Load() != 2 {
		t.Fatalf("posts: %d", posts.Load())
	}
}
