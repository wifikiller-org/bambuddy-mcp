package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
)

func TestPreviewBindingAndBoundedSource(t *testing.T) {
	path := filepath.Join(t.TempDir(), "source.3mf")
	if err := os.WriteFile(path, []byte("source"), 0600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("source"))
	result := &analysis.RetargetResult{SourceSHA256: hex.EncodeToString(sum[:]), OutputSHA256: strings.Repeat("a", 64)}
	if _, err := readSource(path, 5); err == nil {
		t.Fatal("oversized source accepted")
	}
	if _, err := readSource(path, 6); err != nil {
		t.Fatal(err)
	}
	if err := verifyPreview(path, result.SourceSHA256, result.OutputSHA256, result, 6); err != nil {
		t.Fatal(err)
	}
	for _, changedInput := range []string{"target profile", "filament color", "build plate"} {
		t.Run(changedInput, func(t *testing.T) {
			changed := *result
			changed.OutputSHA256 = strings.Repeat("b", 64)
			if err := verifyPreview(path, result.SourceSHA256, result.OutputSHA256, &changed, 6); err == nil {
				t.Fatal("changed output accepted")
			}
		})
	}
	if err := os.WriteFile(path, []byte("change"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := verifyPreview(path, result.SourceSHA256, result.OutputSHA256, result, 6); err == nil {
		t.Fatal("changed source accepted")
	}
	if err := os.WriteFile(path, []byte("oversize"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := verifyPreview(path, result.SourceSHA256, result.OutputSHA256, result, 6); err == nil {
		t.Fatal("oversized source recheck accepted")
	}
}
