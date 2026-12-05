package bambuddy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
)

type presetWriteAuth struct {
	base, username, passwordFile string
}

// PresetWriteRejected means the request was not sent or was denied by auth.
type PresetWriteRejected struct{ error }

// ConfigurePresetWriteAuth is only called during startup. The file is read
// again before each login so a mounted secret can be rotated.
func (c *Client) ConfigurePresetWriteAuth(enabled, username, passwordFile string) error {
	switch enabled {
	case "", "false":
		return nil
	case "true":
	default:
		return fmt.Errorf("BAMBUDDY_PRESET_WRITE_AUTH_ENABLED must be true or false")
	}
	u, err := url.Parse(c.Base)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("preset write authentication requires a trusted HTTPS BAMBUDDY_URL")
	}
	if strings.TrimSpace(username) == "" || passwordFile == "" {
		return fmt.Errorf("preset write authentication requires BAMBUDDY_PRESET_WRITE_USERNAME and BAMBUDDY_PRESET_WRITE_PASSWORD_FILE")
	}
	if _, err := readPresetPassword(passwordFile); err != nil {
		return err
	}
	c.presetWrite = &presetWriteAuth{base: c.Base, username: username, passwordFile: passwordFile}
	return nil
}

func (c *Client) PresetWriteAuthEnabled() bool { return c.presetWrite != nil }

func readPresetPassword(path string) (string, error) {
	const maxBytes = 1024
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("BAMBUDDY_PRESET_WRITE_PASSWORD_FILE must be a readable regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("cannot open BAMBUDDY_PRESET_WRITE_PASSWORD_FILE")
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || len(raw) > maxBytes {
		return "", fmt.Errorf("cannot read BAMBUDDY_PRESET_WRITE_PASSWORD_FILE or password too long")
	}
	password := strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
	if password == "" {
		return "", fmt.Errorf("BAMBUDDY_PRESET_WRITE_PASSWORD_FILE is empty")
	}
	return password, nil
}

func validPresetWrite(method, path string, input map[string]any) bool {
	switch method {
	case http.MethodPost:
		kind, _ := input["preset_type"].(string)
		return path == "/local-presets/" && (kind == "process" || kind == "filament")
	case http.MethodPut, http.MethodDelete:
		raw, ok := strings.CutPrefix(path, "/local-presets/")
		id, err := strconv.Atoi(raw)
		return ok && err == nil && id > 0 && strconv.Itoa(id) == raw
	default:
		return false
	}
}

// WriteLocalPreset is only for the typed process/filament workflows, which
// verify the actual preset type and ID by API-key read before update/delete.
func (c *Client) WriteLocalPreset(ctx context.Context, method, path string, input map[string]any) (any, error) {
	if !validPresetWrite(method, path, input) {
		return nil, fmt.Errorf("local preset write endpoint, method or type not allowed")
	}
	auth := c.presetWrite
	if auth == nil {
		var payload any
		if input != nil {
			payload = input
		}
		value, err := c.JSON(ctx, method, path, payload)
		var status *HTTPError
		if errors.As(err, &status) && status.Status == 403 {
			return nil, fmt.Errorf("local preset write denied for API key; BamBuddy 1.3.2 requires user permission settings:update: %w", err)
		}
		return value, err
	}
	var body io.Reader
	if input != nil {
		raw, err := json.Marshal(input)
		if err != nil {
			return nil, &PresetWriteRejected{errors.New("invalid local preset write payload; no write sent")}
		}
		body = bytes.NewReader(raw)
	}
	// Never forward the password or token on redirects or attach cookies.
	client := *c.HTTP
	client.CheckRedirect, client.Jar = refuseRedirect, nil
	token, err := auth.login(ctx, &client)
	if err != nil {
		return nil, &PresetWriteRejected{err}
	}
	raw, err := request(ctx, &client, auth.base, method, path, "application/json", body, 4<<20, "Authorization", "Bearer "+token)
	if err != nil {
		var status *HTTPError
		if errors.As(err, &status) {
			switch status.Status {
			case 401:
				return nil, &PresetWriteRejected{errors.New("BamBuddy HTTP 401: preset write session rejected or expired; write not retried")}
			case 403:
				return nil, &PresetWriteRejected{errors.New("BamBuddy HTTP 403: preset write user needs settings:update; write not retried")}
			default:
				return nil, fmt.Errorf("BamBuddy HTTP %d (%s %s); write not retried", status.Status, method, path)
			}
		}
		return nil, fmt.Errorf("BamBuddy preset write transport or response failed; write not retried")
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, fmt.Errorf("invalid BamBuddy preset write response; write not retried")
	}
	return value, nil
}

func (a *presetWriteAuth) login(ctx context.Context, client *http.Client) (string, error) {
	password, err := readPresetPassword(a.passwordFile)
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(map[string]string{"username": a.username, "password": password})
	if err != nil {
		return "", fmt.Errorf("cannot encode BamBuddy preset write login; no write sent")
	}
	reply, err := request(ctx, client, a.base, http.MethodPost, "/auth/login", "application/json", bytes.NewReader(raw), 64<<10, "", "")
	if err != nil {
		var status *HTTPError
		if errors.As(err, &status) {
			return "", fmt.Errorf("BamBuddy preset write login rejected (HTTP %d); no write sent", status.Status)
		}
		return "", fmt.Errorf("BamBuddy preset write login transport or response failed; no write sent")
	}
	var session struct {
		Token string `json:"access_token"`
		Type  string `json:"token_type"`
		MFA   bool   `json:"requires_2fa"`
	}
	if json.Unmarshal(reply, &session) != nil {
		return "", fmt.Errorf("invalid BamBuddy preset write login response; no write sent")
	}
	if session.MFA {
		return "", fmt.Errorf("BamBuddy preset write login requires interactive MFA; no write sent")
	}
	if session.Type != "bearer" || session.Token == "" || strings.HasPrefix(session.Token, "bb_") ||
		strings.IndexFunc(session.Token, func(r rune) bool { return r <= ' ' || r >= 127 }) >= 0 {
		return "", fmt.Errorf("BamBuddy preset write login returned no valid user bearer token; no write sent")
	}
	return session.Token, nil
}
