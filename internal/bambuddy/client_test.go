package bambuddy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClient(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "test-key" {
			t.Error("missing API key")
		}
		switch r.URL.Path {
		case "/api/v1/library/files":
			if r.Method == "POST" {
				f, h, e := r.FormFile("file")
				if e != nil {
					t.Error(e)
					w.WriteHeader(400)
					return
				}
				defer f.Close()
				if h.Filename != "model.3mf" {
					t.Error("filename")
				}
			}
			w.Write([]byte(`{"id":1}`))
		case "/api/v1/library/files/1/download":
			w.Write([]byte("test"))
		default:
			w.WriteHeader(404)
		}
	}))
	defer s.Close()
	c := New(s.URL, "test-key")
	ctx := context.Background()
	if _, e := c.JSON(ctx, "GET", "/library/files", nil); e != nil {
		t.Fatal(e)
	}
	if _, e := c.Upload(ctx, "model.3mf", []byte("test")); e != nil {
		t.Fatal(e)
	}
	if _, e := c.Upload(ctx, "../model.3mf", []byte("test")); e == nil {
		t.Fatal("accepted invalid filename")
	}
	if b, e := c.Download(ctx, 1); e != nil || string(b) != "test" {
		t.Fatalf("download: %q %v", b, e)
	}
	if _, e := c.Download(ctx, 0); e == nil {
		t.Fatal("accepted invalid id")
	}
}
