package analysis

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// RetargetOwnership carries pinned preset membership and caller assertions.
type RetargetOwnership struct {
	SlicerVersion string            `json:"slicer_version"`
	Provenance    string            `json:"provenance"`
	SchemaSHA256  string            `json:"schema_sha256"`
	Keys          map[string]string `json:"keys"`
}

type RetargetRequest struct {
	Machine       ResolvedProfileBundle   `json:"machine"`
	Filaments     []ResolvedProfileBundle `json:"filaments"`
	Colors        []string                `json:"colors"`
	BedType       string                  `json:"bed_type"`
	SourceProcess ResolvedProfileBundle   `json:"source_process"`
	Provenance    ProfileBundleIdentity   `json:"profile_provenance"`
	Ownership     RetargetOwnership       `json:"ownership"`
}

type RetargetChange struct {
	Key             string          `json:"key"`
	Scope           string          `json:"scope"`
	Original        json.RawMessage `json:"original"`
	OriginalPresent bool            `json:"original_present"`
	Transformed     json.RawMessage `json:"transformed"`
	Classification  string          `json:"classification"`
	Reason          string          `json:"reason"`
	Ownership       []string        `json:"ownership,omitempty"`
	OwnershipSource []string        `json:"ownership_source,omitempty"`
}

type RetargetResult struct {
	SourceSHA256      string                    `json:"source_sha256"`
	OutputSHA256      string                    `json:"output_sha256"`
	Diff              []RetargetChange          `json:"diff"`
	Geometry          LayoutValidation          `json:"geometry"`
	Provenance        ProfileBundleIdentity     `json:"profile_provenance"`
	Ownership         RetargetOwnership         `json:"ownership"`
	LegacyConversions []ProfileLegacyConversion `json:"legacy_conversions,omitempty"`
	IgnoredTargetKeys []RetargetIgnoredKey      `json:"ignored_target_keys,omitempty"`
	Validation        string                    `json:"validation"`
	Warnings          []string                  `json:"warnings"`
}

type RetargetIgnoredKey struct {
	Key    string          `json:"key"`
	Source string          `json:"source"`
	Reason string          `json:"reason"`
	Value  json.RawMessage `json:"target_value"`
}

var retargetColor = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

func retargetMetadataKey(key string) bool {
	switch key {
	case "name", "type", "inherits", "from", "instantiation", "version", "setting_id", "filament_id", "description", "compatible_printers", "compatible_printers_condition", "include", "printer_settings_id", "filament_settings_id":
		return true
	}
	return false
}

func retargetEqual(a, b json.RawMessage) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	var x, y any
	da, db := json.NewDecoder(bytes.NewReader(a)), json.NewDecoder(bytes.NewReader(b))
	da.UseNumber()
	db.UseNumber()
	return da.Decode(&x) == nil && db.Decode(&y) == nil && reflect.DeepEqual(x, y)
}

func retargetHostKey(key string) bool {
	return key == "print_host" || key == "print_host_webui" || strings.HasPrefix(key, "printhost_")
}

var retargetExtruderKeys = []string{
	"printer_extruder_id", "print_extruder_id", "physical_extruder_map", "filament_map",
	"filament_map_mode", "filament_volume_map", "filament_nozzle_map", "master_extruder_id",
	"printer_extruder_variant", "print_extruder_variant", "filament_extruder_variant",
}

func validateRetargetGeometryOptions(cfg map[string]json.RawMessage) error {
	if raw, present := cfg["bed_exclude_volumes"]; present {
		var value *string
		if json.Unmarshal(raw, &value) != nil || value == nil || *value != "" {
			return fmt.Errorf("unsupported or malformed bed_exclude_volumes")
		}
	}
	if raw, present := cfg["extruder_bed_exclude_volumes"]; present {
		var values []*string
		if json.Unmarshal(raw, &values) != nil || values == nil {
			return fmt.Errorf("unsupported or malformed extruder_bed_exclude_volumes")
		}
		for _, value := range values {
			if value == nil || *value != "" {
				return fmt.Errorf("unsupported or malformed extruder_bed_exclude_volumes")
			}
		}
	}
	return nil
}

func retargetSHA(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func retargetProfileIdentity(profile ResolvedProfileBundle) bool {
	for key, expected := range map[string]string{"type": profile.Category, "name": profile.Name} {
		if value, present := profile.Values[key]; present {
			var actual string
			if json.Unmarshal(value, &actual) != nil || actual != expected {
				return false
			}
		}
	}
	return true
}

// RetargetProject creates a distinct unsliced 3MF without changing the source.
// Only keys classified by the supplied ownership schema can be changed.
func RetargetProject(ctx context.Context, source []byte, req RetargetRequest) (*RetargetResult, []byte, error) {
	fail := func(format string, args ...any) (*RetargetResult, []byte, error) {
		return nil, nil, fmt.Errorf(format, args...)
	}
	digest, digestErr := hex.DecodeString(req.Provenance.BundleDigest)
	if req.Provenance.SlicerVersion != "2.5.4" || digestErr != nil || len(digest) != sha256.Size || req.Provenance.Provenance == "" ||
		req.Ownership.Provenance == "" || req.Ownership.SchemaSHA256 != Orca254OwnershipSHA256 || req.Ownership.SlicerVersion != req.Provenance.SlicerVersion {
		return fail("versioned profile and ownership provenance are required")
	}
	authority, err := verifiedOrcaOptions()
	if err != nil {
		return fail("verified ownership unavailable: %v", err)
	}
	for key, owner := range req.Ownership.Keys {
		option, exists := authority[key]
		if !exists || len(option.Owners) != 1 || option.Owners[0] != owner {
			return fail("ownership assertion for %q conflicts with verified preset membership", key)
		}
	}
	if req.Machine.Category != "machine" || req.Machine.Name == "" || req.Machine.SlicerVersion != req.Provenance.SlicerVersion || !retargetProfileIdentity(req.Machine) ||
		req.SourceProcess.Category != "process" || req.SourceProcess.Name == "" || len(req.SourceProcess.Values) == 0 || req.SourceProcess.SlicerVersion != req.Provenance.SlicerVersion || !retargetProfileIdentity(req.SourceProcess) {
		return fail("machine or source process profile identity/version is invalid")
	}
	if len(req.Filaments) == 0 || len(req.Filaments) > 32 || len(req.Colors) != len(req.Filaments) {
		return fail("ordered filament profiles and colors must have matching nonzero lengths")
	}
	if req.BedType != "Textured PEI Plate" {
		return fail("unsupported build plate %q", req.BedType)
	}
	for i, filament := range req.Filaments {
		if filament.Category != "filament" || filament.Name == "" || filament.SlicerVersion != req.Provenance.SlicerVersion || !retargetProfileIdentity(filament) || !retargetColor.MatchString(req.Colors[i]) {
			return fail("invalid filament profile, version or color at position %d", i+1)
		}
		var compatible []string
		if json.Unmarshal(filament.Values["compatible_printers"], &compatible) != nil || !containsExact(compatible, req.Machine.Name) {
			return fail("filament position %d does not explicitly identify target printer compatibility", i+1)
		}
		var material []string
		if json.Unmarshal(filament.Values["filament_type"], &material) != nil || len(material) != 1 || material[0] == "" {
			return fail("filament position %d has no unambiguous material type", i+1)
		}
	}
	for _, profile := range append([]ResolvedProfileBundle{req.Machine}, req.Filaments...) {
		for _, key := range retargetExtruderKeys {
			if _, present := profile.Values[key]; present {
				return fail("target %s profile %q contains unsupported extruder assignment %q", profile.Category, profile.Name, key)
			}
		}
		if err := validateRetargetGeometryOptions(profile.Values); err != nil {
			return fail("target %s profile %q: %v", profile.Category, profile.Name, err)
		}
	}
	if _, ok := rectangularBed(req.Machine.Values["printable_area"]); !ok {
		return fail("target machine has no supported rectangular printable_area")
	}
	if _, ok := positiveConfigNumber(req.Machine.Values["printable_height"]); !ok {
		return fail("target machine has no valid printable_height")
	}
	var nozzle []string
	if json.Unmarshal(req.Machine.Values["nozzle_diameter"], &nozzle) != nil || len(nozzle) != 1 || nozzle[0] == "" {
		return fail("target machine nozzle_diameter must contain one value")
	}
	if n, ok := configFloat(req.Machine.Values, "nozzle_diameter", 0); !ok || n <= 0 || n > 2 {
		return fail("invalid target nozzle diameter")
	}
	var printerModel string
	if json.Unmarshal(req.Machine.Values["printer_model"], &printerModel) != nil || printerModel == "" {
		return fail("target printer_model is required")
	}
	archive, err := OpenProjectArchive(source)
	if err != nil {
		return fail("source archive: %v", err)
	}
	if archive.Sliced {
		return fail("source must be an unsliced project")
	}
	if err := archive.VerifyContext(ctx); err != nil {
		return fail("source archive integrity: %v", err)
	}
	before, err := PrepareSlice(source, 0)
	if err != nil {
		return fail("source project layout: %v", err)
	}
	if len(before.Layout.Plates) != 1 {
		return fail("retargeting currently requires exactly one plate")
	}
	raw, err := archive.Read(ProjectSettingsMember)
	if err != nil {
		return fail("source settings: %v", err)
	}
	original, err := decodeProfileObject(raw)
	if err != nil {
		return fail("source settings: %v", err)
	}
	for key, raw := range original {
		if !retargetHostKey(key) {
			continue
		}
		var value *string
		if json.Unmarshal(raw, &value) != nil || value == nil || *value != "" {
			return fail("source contains nonempty or malformed print-host setting %q", key)
		}
	}
	var sourceNozzle []string
	if json.Unmarshal(original["nozzle_diameter"], &sourceNozzle) != nil || len(sourceNozzle) != 1 || sourceNozzle[0] == "" {
		return fail("source nozzle_diameter must contain exactly one valid nozzle")
	}
	if n, ok := configFloat(original, "nozzle_diameter", 0); !ok || n <= 0 || n > 2 {
		return fail("invalid source nozzle diameter")
	}
	for _, key := range retargetExtruderKeys {
		if _, present := original[key]; present {
			return fail("source %s requires unsupported extruder assignment validation", key)
		}
		if err := validateRetargetGeometryOptions(original); err != nil {
			return fail("source: %v", err)
		}
	}
	for _, key := range []string{"filament_multi_colour", "filament_colour_type", "filament_is_mixed", "filament_mixed_components", "filament_mixed_sublayer_ratios", "filament_mixed_gradient", "filament_mixed_gradient_range", "filament_mixed_gradient_curve", "filament_mixed_gradient_per_part"} {
		if _, present := original[key]; present {
			return fail("source %s requires unsupported multicolor metadata conversion", key)
		}
	}
	for _, plate := range before.Model.Plates {
		if bed, present := plate.Settings["bed_type"]; present && bed != "Default Plate" && bed != req.BedType {
			return fail("plate bed_type %q conflicts with requested build plate %q", bed, req.BedType)
		}
		for _, key := range []string{"filament_maps", "filament_map_mode", "filament_volume_maps", "limit_filament_maps"} {
			if _, present := plate.Settings[key]; present {
				return fail("plate %s requires unsupported extruder assignment validation", key)
			}
		}
	}
	if stringValue(original, "print_settings_id") != req.SourceProcess.Name {
		return fail("source process profile identity does not match the project")
	}
	oldFilaments, ok := stringArray(original, "filament_settings_id")
	if !ok || len(oldFilaments) != len(req.Filaments) {
		return fail("source filament positions do not match requested assignments")
	}
	if rawGroups, present := original["inherits_group"]; present {
		var groups []*string
		if json.Unmarshal(rawGroups, &groups) != nil || len(groups) != len(oldFilaments)+2 {
			return fail("inherits_group is ambiguous")
		}
		for i, group := range groups {
			if group == nil || (i > 0 && *group != "") {
				return fail("inherits_group contains invalid or unsupported machine/filament inheritance")
			}
		}
	}
	if indices, present := original["filament_self_index"]; present {
		var values []string
		if json.Unmarshal(indices, &values) != nil || len(values) != len(oldFilaments) {
			return fail("unsupported filament_self_index variants")
		}
		for i, index := range values {
			if index != fmt.Sprint(i+1) {
				return fail("unsupported filament_self_index assignment")
			}
		}
	}
	protected := map[string]bool{}
	for key := range req.SourceProcess.Values {
		if !retargetMetadataKey(key) {
			protected[key] = true
		}
	}
	if rawGroups, present := original["different_settings_to_system"]; present {
		var groups []*string
		if json.Unmarshal(rawGroups, &groups) != nil || len(groups) != len(oldFilaments)+2 {
			return fail("different_settings_to_system groups are ambiguous")
		}
		for _, group := range groups {
			if group == nil {
				return fail("different_settings_to_system contains a null group")
			}
		}
		overrides, err := ProcessOverrideKeys(*groups[0])
		if err != nil {
			return fail("process override metadata: %v", err)
		}
		for key := range overrides {
			protected[key] = true
		}
		for _, group := range groups[1:] {
			keys, err := ProcessOverrideKeys(*group)
			if err != nil || len(keys) != 0 {
				return fail("machine or filament override metadata cannot be safely retargeted")
			}
		}
	}
	for key := range original {
		option, known := authority[key]
		if !known || len(option.Owners) != 1 || retargetHostKey(key) {
			continue
		}
		switch option.Owners[0] {
		case "machine":
			if _, present := req.Machine.Values[key]; !present && key != "printer_settings_id" {
				return fail("target machine profile omits source setting %q; target default is not verified", key)
			}
		case "filament":
			if key == "filament_settings_id" {
				continue
			}
			for i, profile := range req.Filaments {
				if _, present := profile.Values[key]; !present {
					return fail("target filament profile %d omits source setting %q; target default is not verified", i+1, key)
				}
			}
		}
	}
	target := make(map[string]json.RawMessage, len(original))
	for key, value := range original {
		target[key] = append(json.RawMessage(nil), value...)
	}
	changes := map[string]RetargetChange{}
	var ignored []RetargetIgnoredKey
	set := func(key string, value json.RawMessage, owner, classification, reason string) error {
		if retargetEqual(original[key], value) {
			if owner != "" {
				option, verified := authority[key]
				if !verified || len(option.Owners) != 1 || option.Owners[0] != owner || IsProcessSetting(key) || protected[key] || req.Ownership.Keys[key] != owner {
					return fmt.Errorf("effective equivalence of unchanged setting %q cannot be established as %s", key, owner)
				}
			}
			return nil
		}
		if owner != "" {
			option, verified := authority[key]
			if !verified || len(option.Owners) != 1 || option.Owners[0] != owner || IsProcessSetting(key) || protected[key] || req.Ownership.Keys[key] != owner {
				return fmt.Errorf("ambiguous or process-owned setting %q cannot be changed as %s", key, owner)
			}
		}
		if previous, exists := changes[key]; exists && !retargetEqual(previous.Transformed, value) {
			return fmt.Errorf("ambiguous overlapping target setting %q", key)
		}
		target[key] = append(json.RawMessage(nil), value...)
		_, originalPresent := original[key]
		change := RetargetChange{Key: key, Scope: "project", Original: original[key], OriginalPresent: originalPresent, Transformed: value, Classification: classification, Reason: reason}
		if option, exists := authority[key]; exists {
			change.Ownership = append([]string(nil), option.Owners...)
			change.OwnershipSource = append([]string(nil), option.Sources...)
		} else {
			change.Ownership = []string{"reviewed_special_case"}
		}
		changes[key] = change
		return nil
	}
	machineKeys := make([]string, 0, len(req.Machine.Values))
	for key := range req.Machine.Values {
		machineKeys = append(machineKeys, key)
	}
	sort.Strings(machineKeys)
	for _, key := range machineKeys {
		if retargetMetadataKey(key) || retargetHostKey(key) {
			continue
		}
		value := req.Machine.Values[key]
		if (key == "extruder_height_gap" || key == "print_in_clockwise") && req.Provenance.BundleDigest == "367bec5992beb1f5c1b663c5743a7ec0ff5b7ef4e1822c595097d4f17fd66a13" {
			ignored = append(ignored, RetargetIgnoredKey{Key: key, Value: value,
				Source: "OrcaSlicer@74449c731fb5ebcbb13dd950aa2016feef83a76c:src/libslic3r/PrintConfig.cpp:10058-10062",
				Reason: "unregistered profile option cleared by legacy loading; an existing project key is preserved"})
			continue
		}
		if err := set(key, value, "machine", "requested_machine_change", "resolved target machine profile"); err != nil {
			return fail("%v", err)
		}
	}
	filamentKeys := map[string]bool{}
	for _, profile := range req.Filaments {
		for key := range profile.Values {
			if !retargetMetadataKey(key) && !retargetHostKey(key) {
				filamentKeys[key] = true
			}
		}
	}
	orderedFilamentKeys := make([]string, 0, len(filamentKeys))
	for key := range filamentKeys {
		orderedFilamentKeys = append(orderedFilamentKeys, key)
	}
	sort.Strings(orderedFilamentKeys)
	for _, key := range orderedFilamentKeys {
		if _, exists := req.Machine.Values[key]; exists && !retargetMetadataKey(key) {
			return fail("ambiguous overlapping target setting %q", key)
		}
		values := make([]json.RawMessage, len(req.Filaments))
		for i, profile := range req.Filaments {
			var items []json.RawMessage
			if json.Unmarshal(profile.Values[key], &items) != nil || len(items) != 1 {
				return fail("filament setting %q at position %d is missing or not a single-position array", key, i+1)
			}
			values[i] = items[0]
		}
		value, err := json.Marshal(values)
		if err != nil {
			return fail("filament setting %q: %v", key, err)
		}
		if err := set(key, value, "filament", "requested_filament_change", "resolved target filament profiles in position order"); err != nil {
			return fail("%v", err)
		}
	}
	names := make([]string, len(req.Filaments))
	ids := make([]string, len(req.Filaments))
	for i, filament := range req.Filaments {
		names[i] = filament.Name
		if _, exists := original["filament_ids"]; exists {
			if json.Unmarshal(filament.Values["filament_id"], &ids[i]) != nil || ids[i] == "" {
				return fail("target filament position %d has no filament_id", i+1)
			}
		}
		validateScoped := func(scope string, settings map[string]string) error {
			for key, value := range settings {
				if _, changed := changes[key]; changed {
					return fmt.Errorf("%s overrides target setting %q", scope, key)
				}
				if key == "extruder" || key == "support_filament" || key == "support_interface_filament" {
					n, err := strconv.Atoi(value)
					if err != nil || n < 0 || n > len(req.Filaments) {
						return fmt.Errorf("%s has invalid %s assignment %q", scope, key, value)
					}
				}
			}
			return nil
		}
		for _, object := range before.Model.Objects {
			if err := validateScoped("object "+object.ID, object.Settings); err != nil {
				return fail("%v", err)
			}
			for _, part := range object.Parts {
				if err := validateScoped("object "+object.ID+" part "+part.ID, part.Settings); err != nil {
					return fail("%v", err)
				}
			}
		}
		for _, plate := range before.Model.Plates {
			if err := validateScoped("plate", plate.Settings); err != nil {
				return fail("%v", err)
			}
			for _, instance := range plate.Instances {
				if err := validateScoped("plate instance", instance.Settings); err != nil {
					return fail("%v", err)
				}
			}
		}
	}
	for _, metadata := range []struct {
		key, classification, reason string
		value                       any
	}{
		{"printer_settings_id", "required_dependent_metadata_change", "target machine profile identity", req.Machine.Name},
		{"filament_settings_id", "required_dependent_metadata_change", "target filament profile identities", names},
		{"filament_colour", "requested_filament_change", "requested filament colors", req.Colors},
		{"curr_bed_type", "requested_build_plate_change", "requested build plate", req.BedType},
	} {
		value, _ := json.Marshal(metadata.value)
		if err := set(metadata.key, value, "", metadata.classification, metadata.reason); err != nil {
			return fail("%v", err)
		}
	}
	if raw, present := target["belt_printer"]; present {
		var value string
		if (json.Unmarshal(raw, &value) != nil || (value != "0" && value != "false")) && string(raw) != "false" {
			return fail("enabled or invalid belt_printer is unsupported")
		}
	}
	if raw, present := target["bed_exclude_area"]; present {
		if _, ok := bedExclusions(raw); !ok {
			return fail("unsupported bed_exclude_area representation")
		}
	}
	if err := validateRetargetGeometryOptions(target); err != nil {
		return fail("merged settings: %v", err)
	}
	wrappingEnabled, wrappingKnown := wrappingDetection(target)
	if !wrappingKnown {
		return fail("wrapping detection flag is unreadable")
	}
	if wrappingEnabled {
		if _, ok := bedExclusions(target["wrapping_exclude_area"]); !ok {
			return fail("wrapping detection is enabled but wrapping_exclude_area is unreadable")
		}
	}
	for _, alias := range orca254LegacyAliases {
		if _, legacy := target[alias.from]; legacy {
			if _, canonical := target[alias.to]; canonical {
				return fail("assembled settings contain both legacy %q and %q", alias.from, alias.to)
			}
		}
	}
	if _, exists := original["filament_ids"]; exists {
		value, _ := json.Marshal(ids)
		if err := set("filament_ids", value, "", "required_dependent_metadata_change", "target filament IDs"); err != nil {
			return fail("%v", err)
		}
	}
	settings, err := json.Marshal(target)
	if err != nil {
		return fail("encode target settings: %v", err)
	}
	edited, err := archive.ReplaceSettings(map[string][]byte{ProjectSettingsMember: settings})
	if err != nil {
		return fail("construct target archive: %v", err)
	}
	output, err := OpenProjectArchive(edited)
	if err != nil {
		return fail("reopen target archive: %v", err)
	}
	if err := output.VerifyContext(ctx); err != nil {
		return fail("target archive integrity: %v", err)
	}
	if err := verifyRetargetMembers(ctx, archive, output); err != nil {
		return fail("target archive preservation: %v", err)
	}
	after, err := PrepareSlice(edited, 0)
	if err != nil || !reflect.DeepEqual(before.Layout, after.Layout) ||
		!reflect.DeepEqual(before.Model.Objects, after.Model.Objects) || !reflect.DeepEqual(before.Model.Plates, after.Model.Plates) {
		return fail("target project geometry, placement or scoped overrides changed: %v", err)
	}
	actualBytes, err := output.Read(ProjectSettingsMember)
	if err != nil {
		return fail("read target settings: %v", err)
	}
	actual, err := decodeProfileObject(actualBytes)
	if err != nil || len(actual) != len(target) {
		return fail("target settings readback is incomplete: %v", err)
	}
	diff := make([]RetargetChange, 0, len(changes))
	for key, value := range actual {
		if !retargetEqual(value, target[key]) {
			return fail("target setting %q differs from requested value", key)
		}
		if !retargetEqual(original[key], value) {
			change, ok := changes[key]
			if !ok {
				return fail("unexpected process or configuration change %q", key)
			}
			change.Transformed = value
			diff = append(diff, change)
		}
	}
	if len(diff) != len(changes) {
		return fail("target settings diff does not match actual changes")
	}
	sort.Slice(diff, func(i, j int) bool { return diff[i].Key < diff[j].Key })
	geometry, err := ValidateProjectLayout(after.Layout, output, 0)
	if err != nil {
		return fail("target geometry: %v", err)
	}
	for _, check := range geometry.Checks {
		if check.PlateXY != "inside" || check.BuildZ != "inside" || check.Exclusions == "possible_conflict" {
			return fail("target geometry outside or unresolved for object %d instance %d (XY: %s, Z: %s, exclusions: %s)", check.ObjectID, check.InstanceID, check.PlateXY, check.BuildZ, check.Exclusions)
		}
	}
	result := &RetargetResult{SourceSHA256: retargetSHA(source), OutputSHA256: retargetSHA(edited), Diff: diff, Geometry: geometry,
		Provenance: req.Provenance, Ownership: req.Ownership, Validation: "archive_and_bounding_boxes_checked_slicer_not_run",
		IgnoredTargetKeys: ignored,
		Warnings:          []string{"ownership and profile provenance are caller supplied", "slicer compatibility, toolpaths, supports, brim and collision clearance are not verified"}}
	result.LegacyConversions = append(result.LegacyConversions, req.Machine.LegacyConversions...)
	for _, profile := range req.Filaments {
		result.LegacyConversions = append(result.LegacyConversions, profile.LegacyConversions...)
	}
	return result, edited, nil
}

func containsExact(values []string, name string) bool {
	for _, value := range values {
		if value == name {
			return true
		}
	}
	return false
}

func verifyRetargetMembers(ctx context.Context, source, output *ProjectArchive) error {
	if len(source.members) != len(output.members) {
		return fmt.Errorf("package member count changed")
	}
	for name, original := range source.members {
		if name == ProjectSettingsMember {
			continue
		}
		copy := output.members[name]
		if copy == nil || original.UncompressedSize64 != copy.UncompressedSize64 {
			return fmt.Errorf("package member %q changed", name)
		}
		a, err := original.Open()
		if err != nil {
			return err
		}
		b, err := copy.Open()
		if err != nil {
			a.Close()
			return err
		}
		ha, hb := sha256.New(), sha256.New()
		_, errA := io.Copy(ha, contextReader{ctx, a})
		_, errB := io.Copy(hb, contextReader{ctx, b})
		a.Close()
		b.Close()
		if errA != nil || errB != nil || !bytes.Equal(ha.Sum(nil), hb.Sum(nil)) {
			return fmt.Errorf("package member %q could not be verified unchanged", name)
		}
	}
	return nil
}
