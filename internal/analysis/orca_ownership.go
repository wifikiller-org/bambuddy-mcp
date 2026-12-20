package analysis

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
)

const Orca254OwnershipSHA256 = "5485548cf40fee0b6ad0dde6374dbeed85d86870c10777fc2933676f2bdabe92"

//go:embed orca-2.5.4-ownership.json
var orca254Ownership []byte

type ownershipOption struct {
	Owners  []string `json:"owners"`
	Sources []string `json:"sources"`
}

type ownershipDocument struct {
	FormatVersion int                        `json:"format_version"`
	Slicer        string                     `json:"slicer"`
	SlicerVersion string                     `json:"slicer_version"`
	Upstream      string                     `json:"upstream"`
	Revision      string                     `json:"revision"`
	SourceSHA256  map[string]string          `json:"source_sha256"`
	Options       map[string]ownershipOption `json:"options"`
}

// LoadOrcaOwnership accepts only the schema generated from the pinned source.
// Preset membership is evidence, not a complete legacy or scoped-option model.
func LoadOrcaOwnership(data []byte) (RetargetOwnership, error) {
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != Orca254OwnershipSHA256 {
		return RetargetOwnership{}, fmt.Errorf("ownership schema digest does not match pinned OrcaSlicer source")
	}
	var document ownershipDocument
	if err := json.Unmarshal(data, &document); err != nil {
		return RetargetOwnership{}, fmt.Errorf("invalid ownership schema: %w", err)
	}
	if document.FormatVersion != 1 || document.Slicer != "OrcaSlicer" || document.SlicerVersion != "2.5.4" ||
		document.Revision != "74449c731fb5ebcbb13dd950aa2016feef83a76c" || document.Upstream != "https://github.com/SoftFever/OrcaSlicer" || len(document.Options) == 0 {
		return RetargetOwnership{}, fmt.Errorf("unsupported ownership schema identity")
	}
	keys := map[string]string{}
	for key, option := range document.Options {
		if key == "" || len(option.Owners) == 0 || len(option.Sources) == 0 {
			return RetargetOwnership{}, fmt.Errorf("invalid ownership entry %q", key)
		}
		seen := map[string]bool{}
		for _, owner := range option.Owners {
			if seen[owner] || !slices.Contains([]string{"machine", "filament", "process", "project"}, owner) {
				return RetargetOwnership{}, fmt.Errorf("duplicate or invalid ownership for %q", key)
			}
			seen[owner] = true
		}
		if len(option.Owners) == 1 && (seen["machine"] || seen["filament"]) {
			keys[key] = option.Owners[0]
		}
	}
	return RetargetOwnership{
		SlicerVersion: document.SlicerVersion,
		Provenance:    document.Upstream + "@" + document.Revision + " preset membership; legacy and scoped behavior incomplete",
		SchemaSHA256:  Orca254OwnershipSHA256,
		Keys:          keys,
	}, nil
}

func verifiedOrcaOptions() (map[string]ownershipOption, error) {
	if _, err := LoadOrcaOwnership(orca254Ownership); err != nil {
		return nil, err
	}
	var document ownershipDocument
	if err := json.Unmarshal(orca254Ownership, &document); err != nil {
		return nil, err
	}
	return document.Options, nil
}
