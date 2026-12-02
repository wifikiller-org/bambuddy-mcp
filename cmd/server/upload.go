package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

func valid3MFName(name string) bool {
	return name != "" && strings.HasSuffix(strings.ToLower(name), ".3mf") && !strings.ContainsAny(name, "/\\\r\n")
}

// serveUpload implements the authenticated POST /files transfer. All request
// parameters and the package are validated before anything is written.
func serveUpload(c *bambuddy.Client, w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	name := q.Get("name")
	if !valid3MFName(name) {
		http.Error(w, "valid .3mf name required", http.StatusBadRequest)
		return
	}
	var folder *int
	if q.Has("folder_id") {
		id, err := strconv.Atoi(q.Get("folder_id"))
		if err != nil || id < 1 {
			http.Error(w, "invalid folder ID", http.StatusBadRequest)
			return
		}
		folder = &id
	}
	expected := q.Get("expected_sha256")
	if expected != "" {
		if decoded, err := hex.DecodeString(expected); err != nil || len(decoded) != sha256.Size {
			http.Error(w, "expected_sha256 must be a 64-digit hex digest", http.StatusBadRequest)
			return
		}
	}
	b, err := readLimited(w, r)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			http.Error(w, "upload exceeds 64 MiB", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "invalid upload", http.StatusBadRequest)
		return
	}
	if expected != "" && !strings.EqualFold(digest(b), expected) {
		http.Error(w, "received SHA-256 differs from expected_sha256", http.StatusBadRequest)
		return
	}
	if _, err = analysis.Member(b, "[Content_Types].xml", 1<<20); err != nil {
		http.Error(w, "invalid 3MF", http.StatusBadRequest)
		return
	}
	if _, err = analysis.Member(b, "3D/3dmodel.model", 32<<20); err != nil {
		http.Error(w, "missing or oversized 3MF model", http.StatusBadRequest)
		return
	}
	v, err := uploadVerified(r.Context(), c, 0, name, b, folder)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func readLimited(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	r.Body = http.MaxBytesReader(w, r.Body, bambuddy.MaxFile)
	defer r.Body.Close()
	return io.ReadAll(r.Body)
}
