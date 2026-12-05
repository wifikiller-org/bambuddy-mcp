package bambuddy

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func presetPasswordFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(path, []byte("initial-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPresetWriteAuthentication(t *testing.T) {
	for _, tc := range []struct {
		name, login, write, want string
	}{
		{name: "success"},
		{name: "login denied", login: "401", want: "login rejected (HTTP 401)"},
		{name: "rate limited", login: "429", want: "login rejected (HTTP 429)"},
		{name: "interactive MFA", login: "mfa", want: "interactive MFA"},
		{name: "bad login response", login: "malformed", want: "invalid BamBuddy preset write login response"},
		{name: "expired token", write: "401", want: "expired"},
		{name: "missing permission", write: "403", want: "settings:update"},
		{name: "redirect", write: "redirect", want: "HTTP 307"},
		{name: "bad write response", write: "malformed", want: "invalid BamBuddy preset write response"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logins, writes, reads atomic.Int32
			s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "POST /api/v1/auth/login":
					logins.Add(1)
					var input map[string]string
					if r.Header.Get("X-API-Key") != "" || r.Header.Get("Authorization") != "" ||
						json.NewDecoder(r.Body).Decode(&input) != nil ||
						input["username"] != "preset-user" || input["password"] != "rotated-secret" {
						t.Error("login sent incorrect credentials")
					}
					switch tc.login {
					case "401":
						w.WriteHeader(401)
					case "429":
						w.WriteHeader(429)
					case "mfa":
						w.Write([]byte(`{"requires_2fa":true,"pre_auth_token":"private-token"}`))
						return
					case "":
						w.Write([]byte(`{"access_token":"private-token","token_type":"bearer"}`))
						return
					}
					w.Write([]byte("rotated-secret private-token"))
				case "PUT /api/v1/local-presets/12":
					writes.Add(1)
					if r.Header.Get("X-API-Key") != "" || r.Header.Get("Authorization") != "Bearer private-token" {
						t.Error("preset write sent incorrect credential")
					}
					switch tc.write {
					case "401":
						w.WriteHeader(401)
					case "403":
						w.WriteHeader(403)
					case "redirect":
						w.Header().Set("Location", "/api/v1/printers/")
						w.WriteHeader(307)
					case "":
						w.Write([]byte(`{"id":12}`))
						return
					}
					w.Write([]byte("rotated-secret private-token"))
				case "GET /api/v1/local-presets/12":
					reads.Add(1)
					if r.Header.Get("X-API-Key") != "test-key" || r.Header.Get("Authorization") != "" {
						t.Error("readback sent incorrect credential")
					}
					w.Write([]byte(`{"id":12}`))
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer s.Close()
			c := New(s.URL, "test-key")
			c.HTTP = s.Client()
			passwordFile := presetPasswordFile(t)
			if err := c.ConfigurePresetWriteAuth("true", "preset-user", passwordFile); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(passwordFile, []byte("rotated-secret\r\n"), 0600); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			for _, req := range [][2]string{{"GET", "/local-presets/12"}, {"POST", "/local-presets/import"}, {"PUT", "/local-presets/12?x=y"}, {"DELETE", "/local-presets/0"}, {"PUT", "/printers/12"}, {"POST", "/local-presets/"}} {
				if _, err := c.WriteLocalPreset(ctx, req[0], req[1], map[string]any{"preset_type": "printer"}); err == nil {
					t.Errorf("allowed forbidden request %v", req)
				}
			}
			_, err := c.WriteLocalPreset(ctx, "PUT", "/local-presets/12", map[string]any{"name": "PETG"})
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "private-token") || strings.Contains(err.Error(), "rotated-secret") {
				t.Fatalf("unexpected error for %s: %v", tc.name, err)
			}
			if _, err := c.JSON(ctx, "GET", "/local-presets/12", nil); err != nil {
				t.Fatal(err)
			}
			wantWrites := int32(1)
			if tc.login != "" {
				wantWrites = 0
			}
			if logins.Load() != 1 || writes.Load() != wantWrites || reads.Load() != 1 {
				t.Fatalf("login=%d write=%d read=%d", logins.Load(), writes.Load(), reads.Load())
			}
		})
	}
}

func TestPresetWriteAuthConfigurationAndAPIKeyFallback(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/v1/local-presets/" || r.Header.Get("X-API-Key") != "test-key" || r.Header.Get("Authorization") != "" {
			t.Error("default preset write changed the API-key request")
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer mock.Close()
	c := New(mock.URL, "test-key")
	if err := c.ConfigurePresetWriteAuth("true", "preset-user", presetPasswordFile(t)); err == nil {
		t.Fatal("allowed plaintext login")
	}
	for _, config := range [][3]string{{"yes", "", ""}, {"true", "", ""}, {"true", "preset-user", filepath.Join(t.TempDir(), "missing")}} {
		secure := New("https://bambuddy.invalid", "test-key")
		if err := secure.ConfigurePresetWriteAuth(config[0], config[1], config[2]); err == nil || secure.PresetWriteAuthEnabled() {
			t.Fatal("accepted invalid write auth configuration")
		}
	}
	if err := c.ConfigurePresetWriteAuth("false", "ignored", "ignored"); err != nil || c.PresetWriteAuthEnabled() {
		t.Fatal("disabled auth not ignored")
	}
	if _, err := c.WriteLocalPreset(context.Background(), "POST", "/local-presets/", map[string]any{"preset_type": "process"}); err == nil || !strings.Contains(err.Error(), "settings:update") {
		t.Fatalf("expected API key permission error, got %v", err)
	}
}
