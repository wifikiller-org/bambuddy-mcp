package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
	"github.com/wifikiller-org/bambuddy-mcp/internal/geometry"
	"github.com/wifikiller-org/bambuddy-mcp/internal/limits"
)

const (
	geometryWorkerRequestLimit = 1 << 20
	geometryWorkerResultLimit  = 8 << 20
	geometryWorkerStderrLimit  = 16 << 10
)

type geometryWorkerSource struct {
	Ref       string `json:"ref"`
	LibraryID int    `json:"library_id"`
	SHA256    string `json:"sha256"`
	FileName  string `json:"file_name"`
}

type geometryWorkerRequest struct {
	Plan    geometry.EditPlan      `json:"plan"`
	Sources []geometryWorkerSource `json:"sources"`
}

type limitedBuffer struct {
	buffer bytes.Buffer
	limit  int
}

func (b *limitedBuffer) Write(value []byte) (int, error) {
	if len(value) > b.limit-b.buffer.Len() {
		return 0, errors.New("geometry worker output exceeded limit")
	}
	return b.buffer.Write(value)
}

func (b *limitedBuffer) Bytes() []byte { return b.buffer.Bytes() }

func previewGeometryEdit(ctx context.Context, client *bambuddy.Client, plan geometry.EditPlan) (geometry.PreviewResult, error) {
	return previewGeometryEditWithExecutable(ctx, client, plan, "")
}

func previewGeometryEditWithExecutable(ctx context.Context, client *bambuddy.Client, plan geometry.EditPlan, executable string) (geometry.PreviewResult, error) {
	if len(plan.Sources) > int(limits.GeometrySources.Value()) {
		return geometry.PreviewResult{}, &geometry.OperationError{Code: "source_count_limit", Message: "plan exceeds the configured source-file limit"}
	}
	if len(plan.Operations) > int(limits.GeometryOperations.Value()) {
		return geometry.PreviewResult{}, &geometry.OperationError{Code: "operation_count_limit", Message: "plan exceeds the configured operation limit"}
	}
	seen := make(map[string]bool, len(plan.Sources))
	for _, source := range plan.Sources {
		if !validGeometryReference(source.Ref) || source.LibraryID < 1 || seen[source.Ref] {
			return geometry.PreviewResult{}, &geometry.OperationError{Code: "invalid_source", Message: "source references must be unique identifiers with positive library IDs"}
		}
		seen[source.Ref] = true
	}

	workspace, err := os.MkdirTemp("", "bambuddy-geometry-preview-")
	if err != nil {
		return geometry.PreviewResult{}, fmt.Errorf("create geometry preview workspace: %w", err)
	}
	defer os.RemoveAll(workspace)
	request := geometryWorkerRequest{Plan: plan, Sources: make([]geometryWorkerSource, 0, len(plan.Sources))}
	var totalBytes int64
	for index, source := range plan.Sources {
		if err := ctx.Err(); err != nil {
			return geometry.PreviewResult{}, err
		}
		data, err := client.DownloadLimited(ctx, source.LibraryID, analysis.ArchiveLimit())
		if err != nil {
			return geometry.PreviewResult{}, fmt.Errorf("download geometry source %q (Library ID %d): %w", source.Ref, source.LibraryID, err)
		}
		totalBytes += int64(len(data))
		if totalBytes > limits.GeometryTempBytes.Value() {
			return geometry.PreviewResult{}, limits.GeometryTempBytes.Error("geometry source temp files", uint64(totalBytes))
		}
		name := fmt.Sprintf("source-%02d.3mf", index)
		path := filepath.Join(workspace, name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			return geometry.PreviewResult{}, fmt.Errorf("stage geometry source %q: %w", source.Ref, err)
		}
		hash := sha256.Sum256(data)
		request.Sources = append(request.Sources, geometryWorkerSource{
			Ref:       source.Ref,
			LibraryID: source.LibraryID,
			SHA256:    hex.EncodeToString(hash[:]),
			FileName:  name,
		})
	}

	input, err := json.Marshal(request)
	if err != nil {
		return geometry.PreviewResult{}, fmt.Errorf("marshal geometry worker request: %w", err)
	}
	if len(input) > geometryWorkerRequestLimit {
		return geometry.PreviewResult{}, fmt.Errorf("geometry worker request exceeds %d bytes", geometryWorkerRequestLimit)
	}
	workerDuration := time.Duration(limits.GeometryRuntimeSeconds.Value()) * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		remaining := time.Until(deadline)
		if remaining < workerDuration {
			workerDuration = remaining
		}
	}
	timeoutCtx, cancel := context.WithTimeout(ctx, workerDuration)
	defer cancel()
	if executable == "" {
		executable, err = os.Executable()
		if err != nil {
			return geometry.PreviewResult{}, fmt.Errorf("locate geometry worker executable: %w", err)
		}
	}
	command := exec.CommandContext(timeoutCtx, executable, "--geometry-worker", workspace)
	command.Stdin = bytes.NewReader(input)
	command.Env = geometryWorkerEnvironment(os.Environ(), limits.GeometryWorkerMemoryMB.Value())
	stdout := &limitedBuffer{limit: geometryWorkerResultLimit}
	stderr := &limitedBuffer{limit: geometryWorkerStderrLimit}
	command.Stdout = stdout
	command.Stderr = stderr
	if err := command.Run(); err != nil {
		if errors.Is(timeoutCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			return geometry.PreviewResult{}, &geometry.OperationError{Code: "worker_timeout", Message: "geometry worker exceeded its configured runtime and was terminated"}
		}
		if ctx.Err() != nil {
			return geometry.PreviewResult{}, ctx.Err()
		}
		message := strings.TrimSpace(string(stderr.Bytes()))
		if message == "" {
			message = err.Error()
		}
		return geometry.PreviewResult{}, &geometry.OperationError{Code: "worker_failed", Message: message}
	}
	var result geometry.PreviewResult
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		return geometry.PreviewResult{}, fmt.Errorf("decode geometry worker response: %w", err)
	}
	return result, nil
}

func runGeometryWorker(directory string) error {
	if !filepath.IsAbs(directory) {
		return errors.New("geometry worker requires an absolute private workspace path")
	}
	info, err := os.Stat(directory)
	if err != nil || !info.IsDir() {
		return errors.New("geometry worker workspace is unavailable")
	}
	data, err := io.ReadAll(io.LimitReader(os.Stdin, geometryWorkerRequestLimit+1))
	if err != nil {
		return fmt.Errorf("read geometry worker request: %w", err)
	}
	if len(data) > geometryWorkerRequestLimit {
		return fmt.Errorf("geometry worker request exceeds %d bytes", geometryWorkerRequestLimit)
	}
	var request geometryWorkerRequest
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		return fmt.Errorf("decode geometry worker request: %w", err)
	}
	if len(request.Sources) != len(request.Plan.Sources) || len(request.Sources) > int(limits.GeometrySources.Value()) {
		return errors.New("geometry worker source count does not match the plan")
	}
	sources := make(map[string]geometry.SourceBody, len(request.Sources))
	var sourceBodies, sourceGeometryBytes int64
	for index, source := range request.Sources {
		expectedName := fmt.Sprintf("source-%02d.3mf", index)
		if source.Ref != request.Plan.Sources[index].Ref || source.LibraryID != request.Plan.Sources[index].LibraryID ||
			source.FileName != expectedName || !validGeometryReference(source.Ref) {
			return errors.New("geometry worker source identity is invalid")
		}
		path := filepath.Join(directory, expectedName)
		fileInfo, err := os.Lstat(path)
		if err != nil || !fileInfo.Mode().IsRegular() || fileInfo.Size() < 1 ||
			fileInfo.Size() > limits.Archive.Value() {
			return fmt.Errorf("geometry worker source %d is missing or outside size limits", index)
		}
		archive, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read staged geometry source %d: %w", index, err)
		}
		hash := sha256.Sum256(archive)
		if hex.EncodeToString(hash[:]) != source.SHA256 {
			return fmt.Errorf("staged geometry source %d hash mismatch", index)
		}
		remainingBodies := limits.GeometryBodies.Value() - sourceBodies
		remainingGeometryBytes := limits.GeometryBytes.Value() - sourceGeometryBytes
		instances, err := analysis.ExtractGeometryInstancesWithResourceLimits(context.Background(), archive, remainingBodies, limits.GeometryVertices.Value(), limits.GeometryFaces.Value(), remainingGeometryBytes)
		if err != nil {
			return fmt.Errorf("extract source %q: %w", source.Ref, err)
		}
		imported := make([]geometry.ImportedBody, len(instances))
		for i, instance := range instances {
			sourceBodies++
			sourceGeometryBytes += int64(len(instance.Mesh.Vertices))*24 + int64(len(instance.Mesh.Faces))*12
			imported[i] = geometry.ImportedBody{
				ObjectID:         instance.ObjectID,
				InstanceID:       instance.InstanceID,
				BuildIndex:       instance.BuildIndex,
				CoordinateSystem: instance.CoordinateSystem,
				Mesh:             instance.Mesh,
			}
		}
		sources[source.Ref] = geometry.SourceBody{
			LibraryID: source.LibraryID,
			SHA256:    source.SHA256,
			Instances: imported,
		}
	}
	result, err := geometry.ExecutePlan(
		context.Background(),
		request.Plan,
		sources,
		int(limits.GeometryBodies.Value()),
		int(limits.GeometryVertices.Value()),
		int(limits.GeometryFaces.Value()),
		int(limits.GeometryBytes.Value()),
		int(limits.GeometrySources.Value()),
		int(limits.GeometryOperations.Value()),
		int(limits.GeometryTempBytes.Value()),
		int(limits.GeometryRuntimeSeconds.Value()),
		int(limits.GeometryParallelism.Value()),
		int(limits.GeometryWorkerMemoryMB.Value()),
		int(limits.Archive.Value()),
		int(limits.Entry.Value()),
		int(limits.Expanded.Value()),
		int(limits.Model.Value()),
		int(limits.ModelTotal.Value()),
		int(limits.Vertices.Value()),
		int(limits.Triangles.Value()),
	)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(os.Stdout)
	if err := encoder.Encode(result); err != nil {
		return fmt.Errorf("encode geometry worker result: %w", err)
	}
	return nil
}

func validGeometryReference(value string) bool {
	if len(value) < 1 || len(value) > 64 {
		return false
	}
	for _, r := range value {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

func geometryWorkerEnvironment(environment []string, memoryLimitMB int64) []string {
	out := make([]string, 0, len(environment)+1)
	for _, entry := range environment {
		if !strings.HasPrefix(entry, "GOMEMLIMIT=") {
			out = append(out, entry)
		}
	}
	return append(out, fmt.Sprintf("GOMEMLIMIT=%dMiB", memoryLimitMB))
}
