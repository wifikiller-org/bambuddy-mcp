package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

func projectZipName(id int) string { return fmt.Sprintf("project_%d.zip", id) }

func nativeProjectZIP(ctx context.Context, c *bambuddy.Client, id int) ([]byte, error) {
	data, err := c.Binary(ctx, nativePath(id)+"/export?format=zip", bambuddy.MaxFile)
	if err != nil {
		return nil, err
	}
	members, err := checkedProjectZIP(data)
	if err != nil {
		return nil, err
	}
	var manifest projectImport
	if err = json.Unmarshal(members["project.json"], &manifest); err != nil || manifest.Name == "" {
		return nil, fmt.Errorf("ZIP has no valid project.json")
	}
	// Upstream writes a fresh timestamp into ZIP member headers each time.
	// Re-encode validated members in a fixed order with canonical headers.
	var normalized bytes.Buffer
	writer := zip.NewWriter(&normalized)
	for _, name := range slices.Sorted(maps.Keys(members)) {
		entry, err := writer.Create(name)
		if err != nil {
			return nil, err
		}
		if _, err := entry.Write(members[name]); err != nil {
			return nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	if normalized.Len() > bambuddy.MaxFile {
		return nil, fmt.Errorf("normalized ZIP exceeds size limit")
	}
	return normalized.Bytes(), nil
}

func projectDownload(w http.ResponseWriter, data []byte, name, mediaType string, err error) {
	if err != nil {
		var api *bambuddy.HTTPError
		if errors.As(err, &api) && (api.Status == 403 || api.Status == 404) {
			http.Error(w, "download unavailable", api.Status)
		} else {
			http.Error(w, "download unavailable", http.StatusBadGateway)
		}
		return
	}
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Write(data)
}

func registerNativeProjectDownloads(mux *http.ServeMux, c *bambuddy.Client) {
	mux.HandleFunc("GET /projects/{id}/export", func(w http.ResponseWriter, r *http.Request) {
		id, err := canonicalFileID(r.PathValue("id"))
		if err != nil {
			http.Error(w, "invalid project ID", http.StatusBadRequest)
			return
		}
		expected := r.URL.Query().Get("sha256")
		if expected != "" {
			if digest, err := hex.DecodeString(expected); err != nil || len(digest) != sha256.Size {
				http.Error(w, "invalid SHA-256", http.StatusBadRequest)
				return
			}
		}
		data, err := nativeProjectZIP(r.Context(), c, id)
		if err == nil && expected != "" && !strings.EqualFold(expected, fmt.Sprintf("%x", sha256.Sum256(data))) {
			http.Error(w, "project export changed; request a fresh export", http.StatusConflict)
			return
		}
		projectDownload(w, data, projectZipName(id), "application/zip", err)
	})
	mux.HandleFunc("GET /projects/{id}/files/{file}/download", func(w http.ResponseWriter, r *http.Request) {
		id, err := canonicalFileID(r.PathValue("id"))
		if err != nil {
			http.Error(w, "invalid project ID", http.StatusBadRequest)
			return
		}
		file, err := canonicalFileID(r.PathValue("file"))
		if err != nil {
			http.Error(w, "invalid file ID", http.StatusBadRequest)
			return
		}
		row, err := projectFileRead(r.Context(), c, projectFile{projectID: projectID{ProjectID: id}, FileID: file})
		if err != nil {
			projectDownload(w, nil, "", "", err)
			return
		}
		name := projectValue[string](row, "filename")
		if !projectSafeName(name) {
			name = fmt.Sprintf("file_%d", file)
		}
		data, err := c.Download(r.Context(), file)
		projectDownload(w, data, name, "application/octet-stream", err)
	})
}
