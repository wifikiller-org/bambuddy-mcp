package analysis

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
)

// Only the lower Z rule may change. The aggregate bounds still govern the
// upper limit, XY, exclusions and overlap coverage.
func checkReconstructionBuildZ(data []byte, project *SliceExpectation, height float64, checks []InstanceGeometryCheck) error {
	parts := make(map[int]map[int]string, len(project.Model.Objects))
	for _, obj := range project.Model.Objects {
		id, err := parseCanonicalInt(obj.ID, 1)
		if err != nil {
			return err
		}
		parts[id] = make(map[int]string, len(obj.Parts))
		for _, p := range obj.Parts {
			partID, err := parseCanonicalInt(p.ID, 1)
			if err != nil {
				return err
			}
			parts[id][partID] = p.Subtype
		}
	}
	return walkGeometryParts(context.Background(), data, true, func(in expandedInstance) error {
		if in.item.NotPrintable {
			return nil
		}
		check := &checks[in.index]
		if check.ObjectID != in.item.ID || check.InstanceID != in.ordinal {
			return fmt.Errorf("cannot resolve part bounds for build item %d", in.index+1)
		}
		subtypes := parts[in.item.ID]
		normals, sunk, unknown := 0, false, false
		state := "inside"
		for _, part := range in.parts {
			switch subtypes[part.id] {
			case "normal_part":
				normals++
				if part.max < part.min {
					state = "empty_printable_part"
				} else if part.max <= layoutEpsilon && state != "empty_printable_part" {
					state = "printable_part_not_above_plate"
				}
				sunk = sunk || part.min < -layoutEpsilon
			case "modifier_part", "negative_part", "support_blocker", "support_enforcer":
				check.ModifierBelowPlate = check.ModifierBelowPlate || part.min < -layoutEpsilon
			default:
				unknown = true
			}
		}
		if state == "inside" {
			switch {
			case unknown:
				check.PrintableZ = "unknown_part_subtype"
				return nil // Never relax the original bounds check without a resolved subtype.
			case normals == 0:
				state = "no_printable_parts"
			case sunk:
				state = "partially_below_plate"
			}
		}
		check.PrintableZ = state
		switch state {
		case "inside", "partially_below_plate":
			bounds := project.Layout.Instances[in.index].Bounds
			if bounds.Max.Z <= height+layoutEpsilon &&
				(bounds.Min.Z >= -layoutEpsilon || sunk || check.ModifierBelowPlate) {
				check.BuildZ = state
			}
		default:
			check.BuildZ = "outside"
		}
		return nil
	})
}

// MaxSource3MF bounds sliced inputs, which can be larger than editable
// projects because they carry G-code.
const MaxSource3MF = 64 << 20

// ErrNoModelGeometry marks sources whose build cannot be expanded into
// meshes, for example plate exports written without model data.
var ErrNoModelGeometry = errors.New("source contains no reconstructable model geometry")

type RemovedMember struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
	Size   uint64 `json:"uncompressed_bytes"`
}

type Reconstruction struct {
	SourceSliced      bool               `json:"source_contains_slicing_artifacts"`
	AlreadyEditable   bool               `json:"already_editable"`
	Removed           []RemovedMember    `json:"removed_members"`
	RemovedReferences []PackageReference `json:"removed_references"`
	Rewritten         []string           `json:"rewritten_members"`
	Preserved         []string           `json:"byte_identical_members"`
	Plates            int                `json:"plates"`
	Objects           int                `json:"objects"`
	Instances         int                `json:"instances"`
	Checks            map[string]string  `json:"checks"`
}

func OpenSourceArchive(data []byte) (*ProjectArchive, error) {
	return openProjectArchive(data)
}

// sliceArtifactReason mirrors the members that mark a project as sliced.
// Bambu Studio writes these only for plates with a valid slice result.
func sliceArtifactReason(name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.HasSuffix(lower, ".gcode"):
		return "embedded G-code toolpath of the previous slice"
	case strings.HasSuffix(lower, ".gcode.md5"):
		return "checksum of the removed embedded G-code"
	case strings.HasSuffix(lower, ".gcode.gz"):
		return "compressed G-code toolpath of the previous slice"
	case lower == "metadata/slice_info.config":
		return "slice report of the previous slice (estimates, filament usage, warnings, object labels)"
	}
	return ""
}

// ReconstructProject returns a re-sliceable project. Only slicing artifacts
// and references to them are removed; every other member is copied verbatim.
func ReconstructProject(data []byte) (*Reconstruction, []byte, error) {
	p, err := OpenSourceArchive(data)
	if err != nil {
		return nil, nil, err
	}
	if err = p.Verify(); err != nil {
		return nil, nil, err
	}
	if p.members[ModelSettingsMember] == nil {
		return nil, nil, fmt.Errorf("%s missing; reconstruction requires a Bambu Studio project", ModelSettingsMember)
	}
	before, err := InspectProjectInstances(data, p)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrNoModelGeometry, err)
	}
	if len(before.Instances) == 0 {
		return nil, nil, ErrNoModelGeometry
	}
	modelBefore, err := ReadModelSettings(data)
	if err != nil {
		return nil, nil, err
	}
	out := &Reconstruction{SourceSliced: p.Sliced, Removed: []RemovedMember{}, RemovedReferences: []PackageReference{}, Rewritten: []string{},
		Preserved: []string{}, Plates: len(before.Plates), Objects: len(modelBefore.Objects), Instances: len(before.Instances), Checks: map[string]string{}}
	remove := map[string]bool{}
	for name, f := range p.members {
		if reason := sliceArtifactReason(name); reason != "" {
			remove[name] = true
			out.Removed = append(out.Removed, RemovedMember{name, reason, f.UncompressedSize64})
		}
	}
	sort.Slice(out.Removed, func(i, j int) bool { return out.Removed[i].Name < out.Removed[j].Name })
	edited := data
	replacements := map[string][]byte{}
	if len(remove) == 0 {
		out.AlreadyEditable = true
	} else {
		edited, err = p.rewritePackage(replacements, remove, func(key, target string) bool {
			return key == "gcode_file" || (strings.HasSuffix(key, "_file") && remove[target])
		}, &out.RemovedReferences, true)
		if err != nil {
			return nil, nil, err
		}
	}
	for name := range replacements {
		out.Rewritten = append(out.Rewritten, name)
	}
	sort.Strings(out.Rewritten)
	if err = verifyReconstruction(p, edited, before, modelBefore, remove, replacements, out); err != nil {
		return nil, nil, fmt.Errorf("reconstructed project could not be verified: %w", err)
	}
	return out, edited, nil
}

func verifyReconstruction(source *ProjectArchive, edited []byte, before InstanceLayout, modelBefore ModelSettings, removed map[string]bool, rewritten map[string][]byte, out *Reconstruction) error {
	q, err := OpenProjectArchive(edited)
	if err != nil {
		return err
	}
	if q.Sliced {
		return fmt.Errorf("slicing artifacts remain")
	}
	if err = q.Verify(); err != nil {
		return err
	}
	if _, err = ReadProjectConfig(q); err != nil {
		return err
	}
	after, err := InspectProjectInstances(edited, q)
	if err != nil {
		return err
	}
	if !sameInstanceLayout(before, after) {
		return fmt.Errorf("instance layout changed")
	}
	modelAfter, err := ReadModelSettings(edited)
	if err != nil {
		return err
	}
	if diff := CompareModels(modelBefore, modelAfter); len(diff.Differences) != 0 {
		return fmt.Errorf("model settings changed at %s", diff.Differences[0].Path)
	}
	for name, f := range source.members {
		g := q.members[name]
		switch {
		case removed[name]:
			if g != nil {
				return fmt.Errorf("%s was not removed", name)
			}
		case g == nil:
			return fmt.Errorf("%s is missing", name)
		case rewritten[name] != nil:
		case f.CRC32 != g.CRC32 || f.UncompressedSize64 != g.UncompressedSize64:
			return fmt.Errorf("%s changed", name)
		default:
			out.Preserved = append(out.Preserved, name)
		}
	}
	if len(q.members) != len(source.members)-len(removed) {
		return fmt.Errorf("unexpected package members")
	}
	sort.Strings(out.Preserved)
	out.Checks["slicing_artifacts"] = "none_remaining"
	out.Checks["mesh_and_model_members"] = "byte_identical"
	out.Checks["project_settings"] = "byte_identical"
	out.Checks["instance_layout"] = "identical_ids_transforms_and_plates"
	out.Checks["model_settings"] = "identical_objects_parts_overrides_and_plate_membership"
	for name := range rewritten {
		if strings.HasSuffix(strings.ToLower(name), ".model") || name == ProjectSettingsMember {
			return fmt.Errorf("%s was rewritten", name)
		}
	}
	return nil
}

func sameInstanceLayout(a, b InstanceLayout) bool {
	if len(a.Instances) != len(b.Instances) || len(a.Plates) != len(b.Plates) {
		return false
	}
	for i := range a.Instances {
		x, y := a.Instances[i], b.Instances[i]
		if x.InstanceIdentity != y.InstanceIdentity || x.BuildItem != y.BuildItem || x.Transform != y.Transform ||
			!reflect.DeepEqual(x.PlateID, y.PlateID) || x.Bounds != y.Bounds {
			return false
		}
	}
	for i := range a.Plates {
		if a.Plates[i].ID != b.Plates[i].ID || a.Plates[i].Name != b.Plates[i].Name {
			return false
		}
	}
	return true
}
