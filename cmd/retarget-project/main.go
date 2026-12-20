// Command retarget-project previews or writes a local, unsliced 3MF copy.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	source := flag.String("source", "", "source 3MF path")
	output := flag.String("output", "", "new output path; omitted for preview")
	sourceSHA := flag.String("source-sha256", "", "previewed source SHA-256; required when writing")
	outputSHA := flag.String("output-sha256", "", "previewed output SHA-256; required when writing")
	bundle := flag.String("bundle", "", "local profile bundle directory")
	vendor := flag.String("vendor", "BBL", "bundle vendor")
	version := flag.String("version", "", "bundle slicer version")
	digest := flag.String("bundle-sha256", "", "expected bundle SHA-256")
	provenance := flag.String("provenance", "", "profile bundle provenance")
	ownership := flag.String("ownership", "", "version-matched ownership JSON path")
	machine := flag.String("machine", "", "target machine profile name")
	process := flag.String("process", "", "source process profile name")
	filament := flag.String("filament", "", "target filament profile name")
	color := flag.String("color", "", "target filament color, #RRGGBB")
	bed := flag.String("bed", "", "target build plate")
	flag.Parse()
	if *source == "" || *bundle == "" || *digest == "" || *version == "" || *provenance == "" || *ownership == "" || *machine == "" || *process == "" || *filament == "" || *color == "" || *bed == "" {
		return fmt.Errorf("all source, bundle, bundle-sha256, version, provenance, ownership, machine, process, filament, color and bed flags are required")
	}
	if *output != "" && (*sourceSHA == "" || *outputSHA == "") {
		return fmt.Errorf("writing requires the previewed -source-sha256 and -output-sha256")
	}
	ctx := context.Background()
	provider, err := analysis.LoadLocalProfileBundle(ctx, *bundle, *vendor, *version, *digest, *provenance)
	if err != nil {
		return err
	}
	m, err := analysis.ResolveProvidedProfile(ctx, provider, "machine", *machine)
	if err != nil {
		return err
	}
	p, err := analysis.ResolveProvidedProfile(ctx, provider, "process", *process)
	if err != nil {
		return err
	}
	f, err := analysis.ResolveProvidedProfile(ctx, provider, "filament", *filament)
	if err != nil {
		return err
	}
	ownershipData, err := os.ReadFile(*ownership)
	if err != nil {
		return err
	}
	schema, err := analysis.LoadOrcaOwnership(ownershipData)
	if err != nil {
		return err
	}
	data, err := readSource(*source, analysis.ArchiveLimit())
	if err != nil {
		return err
	}
	result, transformed, err := analysis.RetargetProject(ctx, data, analysis.RetargetRequest{
		Machine: m, Filaments: []analysis.ResolvedProfileBundle{f}, Colors: []string{*color}, BedType: *bed,
		SourceProcess: p, Provenance: provider.Identity(), Ownership: schema,
	})
	if err != nil {
		return err
	}
	if *output != "" {
		if err := verifyPreview(*source, *sourceSHA, *outputSHA, result, analysis.ArchiveLimit()); err != nil {
			return err
		}
		file, err := os.OpenFile(*output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		n, writeErr := file.Write(transformed)
		closeErr := file.Close()
		if writeErr != nil {
			return fmt.Errorf("output write failed; inspect %s before retrying: %w", *output, writeErr)
		}
		if n != len(transformed) {
			return fmt.Errorf("output write was incomplete; inspect %s before retrying", *output)
		}
		if closeErr != nil {
			return fmt.Errorf("output close failed; inspect %s before retrying: %w", *output, closeErr)
		}
		written, err := os.ReadFile(*output)
		if err != nil {
			return fmt.Errorf("output readback failed; inspect %s before retrying: %w", *output, err)
		}
		sum := sha256.Sum256(written)
		if hex.EncodeToString(sum[:]) != result.OutputSHA256 {
			return fmt.Errorf("output readback digest mismatch; inspect %s before retrying", *output)
		}
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

func readSource(path string, limit int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("source archive exceeds size limit %d", limit)
	}
	return data, nil
}

func verifyPreview(path, sourceSHA, outputSHA string, result *analysis.RetargetResult, limit int64) error {
	if !strings.EqualFold(result.SourceSHA256, sourceSHA) || !strings.EqualFold(result.OutputSHA256, outputSHA) {
		return fmt.Errorf("source or output SHA-256 does not match preview; no output was written")
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(file, limit+1))
	if err != nil {
		return err
	}
	if n > limit {
		return fmt.Errorf("source archive exceeds size limit %d", limit)
	}
	if hex.EncodeToString(hash.Sum(nil)) != result.SourceSHA256 {
		return fmt.Errorf("source changed after preview; no output was written")
	}
	return nil
}
