package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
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
}

type eofNotifyBody struct {
	io.ReadCloser
	eof  chan struct{}
	once sync.Once
}

func (b *eofNotifyBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err == io.EOF {
		b.once.Do(func() { close(b.eof) })
	}
	return n, err
}

func TestQueuedPostDisconnect(t *testing.T) {
	for _, tc := range []struct {
		name, path, headers, body string
		complete                  bool
	}{
		{"partial MCP body", "/mcp", "Content-Length: 100\r\n", "{", false},
		{"complete MCP body", "/mcp", "Content-Length: 2\r\n", "{}", true},
		{"partial upload", "/files", "Content-Length: 100\r\n", "zip", false},
		{"complete upload", "/files", "Content-Length: 3\r\n", "zip", true},
		{"chunked upload", "/files", "Transfer-Encoding: chunked\r\n", "3\r\nzip\r\n0\r\n\r\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("TMPDIR", tmp)
			release, entered, activeDone := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(release) }) }
			h := protectWithWait(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/active" {
					t.Error("disconnected request reached handler")
					return
				}
				close(entered)
				<-release
				w.WriteHeader(http.StatusNoContent)
			}), "secret", 1, 10*time.Second)
			go func() {
				defer close(activeDone)
				r := httptest.NewRequest("GET", "/active", nil)
				r.Header.Set("Authorization", "Bearer secret")
				h.ServeHTTP(httptest.NewRecorder(), r)
			}()
			<-entered
			t.Cleanup(func() { unblock(); <-activeDone })
			eof, started, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/overflow" {
					h.ServeHTTP(w, r)
					return
				}
				r.Body = &eofNotifyBody{ReadCloser: r.Body, eof: eof}
				close(started)
				h.ServeHTTP(w, r)
				close(finished)
			}))
			defer s.Close()
			conn, err := net.Dial("tcp", s.Listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if _, err := fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: test\r\nAuthorization: Bearer secret\r\n%s\r\n%s", tc.path, tc.headers, tc.body); err != nil {
				t.Fatal(err)
			}
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				t.Fatal("request did not reach server")
			}
			if tc.complete {
				select {
				case <-eof:
				case <-time.After(2 * time.Second):
					t.Fatal("queued body was not read to EOF")
				}
				overflow, err := net.Dial("tcp", s.Listener.Addr().String())
				if err != nil {
					t.Fatal(err)
				}
				defer overflow.Close()
				if err := overflow.SetDeadline(time.Now().Add(time.Second)); err != nil {
					t.Fatal(err)
				}
				if _, err := fmt.Fprint(overflow, "POST /overflow HTTP/1.1\r\nHost: test\r\nAuthorization: Bearer secret\r\nContent-Length: 100\r\n\r\nx"); err != nil {
					t.Fatal(err)
				}
				resp, err := http.ReadResponse(bufio.NewReader(overflow), nil)
				if err != nil {
					t.Fatalf("full waiting queue did not reject immediately: %v", err)
				}
				resp.Body.Close()
				if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") != "1" {
					t.Fatalf("overflow: %d, Retry-After %q", resp.StatusCode, resp.Header.Get("Retry-After"))
				}
			}
			conn.Close()
			select {
			case <-finished:
			case <-time.After(2 * time.Second):
				t.Fatal("disconnected POST remained queued")
			}
			// A cancelled request can enter the queue again, proving the
			// disconnected request released its place without freeing a slot.
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			r := httptest.NewRequest("POST", "/mcp", nil).WithContext(ctx)
			r.Header.Set("Authorization", "Bearer secret")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code == http.StatusTooManyRequests {
				t.Fatal("disconnected request retained its queue place")
			}
			files, err := os.ReadDir(tmp)
			if err != nil || len(files) != 0 {
				t.Fatalf("queued body spool not cleaned up: %v, %v", files, err)
			}
		})
	}
}

func TestQueuedRequestBody(t *testing.T) {
	for _, path := range []string{"/mcp", "/files"} {
		t.Run(path, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("TMPDIR", tmp)
			release, entered, activeDone, eof := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
			var once sync.Once
			unblock := func() { once.Do(func() { close(release) }) }
			payload := strings.Repeat("a", 1<<20)
			if path == "/files" {
				payload += "larger than the MCP limit"
			}
			h := protectWithWait(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/active" {
					close(entered)
					<-release
				} else {
					body, err := io.ReadAll(r.Body)
					if err != nil || string(body) != payload {
						t.Errorf("queued body changed: length %d, error %v", len(body), err)
					}
				}
				w.WriteHeader(http.StatusNoContent)
			}), "secret", 1, 5*time.Second)
			go func() {
				defer close(activeDone)
				r := httptest.NewRequest("GET", "/active", nil)
				r.Header.Set("Authorization", "Bearer secret")
				h.ServeHTTP(httptest.NewRecorder(), r)
			}()
			<-entered
			t.Cleanup(func() { unblock(); <-activeDone })
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				r.Body = &eofNotifyBody{ReadCloser: r.Body, eof: eof}
				h.ServeHTTP(w, r)
			}))
			defer s.Close()
			result := make(chan error, 1)
			go func() {
				r, err := http.NewRequest("POST", s.URL+path, strings.NewReader(payload))
				if err != nil {
					result <- err
					return
				}
				r.Header.Set("Authorization", "Bearer secret")
				resp, err := s.Client().Do(r)
				if err == nil {
					resp.Body.Close()
					if resp.StatusCode != http.StatusNoContent {
						err = fmt.Errorf("queued request: status %d", resp.StatusCode)
					}
				}
				result <- err
			}()
			select {
			case <-eof:
			case <-time.After(2 * time.Second):
				t.Fatal("queued body was not buffered")
			}
			unblock()
			if err := <-result; err != nil {
				t.Fatal(err)
			}
			// The response may arrive just before deferred spool cleanup.
			s.Close()
			files, err := os.ReadDir(tmp)
			if err != nil || len(files) != 0 {
				t.Fatalf("queued body spool not cleaned up: %v, %v", files, err)
			}
		})
	}
}
func TestConcurrencyLimitWait(t *testing.T) {
	release := make(chan struct{})
	var entered sync.WaitGroup
	h := protectWithWait(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entered.Done()
		<-release
		w.WriteHeader(204)
	}), "secret", 3, 200*time.Millisecond)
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
	if w := request(); w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "1" {
		t.Errorf("request above limit: got %d, Retry-After %q", w.Code, w.Header().Get("Retry-After"))
	}
	// A burst request waits for a slot instead of failing immediately.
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

func TestQueuedRequestRejections(t *testing.T) {
	for _, tc := range []struct {
		name, path string
		size       int64
		slow       bool
		want       int
	}{
		{"MCP size limit", "/mcp", 1<<20 + 1, false, http.StatusRequestEntityTooLarge},
		{"upload size limit", "/files", bambuddy.MaxFile + 1, false, http.StatusRequestEntityTooLarge},
		{"slow body", "/files", 100, true, http.StatusTooManyRequests},
		{"complete body times out", "/mcp", 2, false, http.StatusTooManyRequests},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("TMPDIR", tmp)
			release, entered, activeDone, finished := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
			h := protectWithWait(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/active" {
					t.Error("rejected request reached handler")
					return
				}
				close(entered)
				<-release
			}), "secret", 1, time.Second)
			go func() {
				defer close(activeDone)
				r := httptest.NewRequest("GET", "/active", nil)
				r.Header.Set("Authorization", "Bearer secret")
				h.ServeHTTP(httptest.NewRecorder(), r)
			}()
			<-entered
			t.Cleanup(func() { close(release); <-activeDone })
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				h.ServeHTTP(w, r)
				close(finished)
			}))
			defer s.Close()
			var resp *http.Response
			var err error
			if tc.slow {
				conn, dialErr := net.Dial("tcp", s.Listener.Addr().String())
				if dialErr != nil {
					t.Fatal(dialErr)
				}
				defer conn.Close()
				if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
					t.Fatal(err)
				}
				if _, err := fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: test\r\nAuthorization: Bearer secret\r\nContent-Length: %d\r\n\r\nx", tc.path, tc.size); err != nil {
					t.Fatal(err)
				}
				resp, err = http.ReadResponse(bufio.NewReader(conn), nil)
			} else {
				r, reqErr := http.NewRequest("POST", s.URL+tc.path, io.LimitReader(zeroReader{}, tc.size))
				if reqErr != nil {
					t.Fatal(reqErr)
				}
				r.Header.Set("Authorization", "Bearer secret")
				client := s.Client()
				client.Timeout = 5 * time.Second
				resp, err = client.Do(r)
			}
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != tc.want {
				t.Fatalf("status %d, want %d", resp.StatusCode, tc.want)
			}
			if tc.want == http.StatusTooManyRequests && resp.Header.Get("Retry-After") != "1" {
				t.Fatal("missing Retry-After")
			}
			<-finished
			files, err := os.ReadDir(tmp)
			if err != nil || len(files) != 0 {
				t.Fatalf("rejected request spool not cleaned up: %v, %v", files, err)
			}
		})
	}
}
