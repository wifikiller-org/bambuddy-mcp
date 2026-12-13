package analysis

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// ObjectMapping explicitly relates a historical object to a geometry object.
type ObjectMapping struct {
	GeometryObject   int `json:"geometry_object_id"`
	HistoricalObject int `json:"historical_object_id"`
}

// ReconstructRequest describes a reconstruction: geometry and structure come
// from the editable source, global print settings from the historical source.
type ReconstructRequest struct {
	Geometry     MergeInput
	Settings     []byte
	Filaments    []int
	Objects      []ObjectMapping
	PlateNames   []MergePlateAssignment
	AcceptObject bool
}

type FilamentMapEntry struct {
	GeometryPosition   int    `json:"geometry_position"`
	HistoricalPosition int    `json:"historical_position"`
	GeometryProfile    string `json:"geometry_profile,omitempty"`
	HistoricalProfile  string `json:"historical_profile,omitempty"`
	GeometryColor      string `json:"geometry_color,omitempty"`
	HistoricalColor    string `json:"historical_color,omitempty"`
	Basis              string `json:"basis"`
	Note               string `json:"note,omitempty"`
}

type SettingDelta struct {
	Key        string `json:"key"`
	Historical string `json:"historical,omitempty"`
	Other      string `json:"other,omitempty"`
}

type SettingsEvidence struct {
	Members               []string                     `json:"members"`
	StoredKeys            int                          `json:"stored_project_setting_keys"`
	GCodePlates           []int                        `json:"gcode_plates"`
	GCodeProven           int                          `json:"stored_keys_confirmed_by_gcode"`
	GCodeDeviations       []SettingDelta               `json:"stored_keys_differing_from_gcode"`
	AppliedGCodeSettings  []SettingDelta               `json:"applied_gcode_settings,omitempty"`
	GCodeNormalizations   []string                     `json:"serialization_normalizations,omitempty"`
	NotInGCode            int                          `json:"stored_keys_absent_from_gcode"`
	GeometryOnlyKeys      []string                     `json:"keys_only_in_geometry_source_left_to_slicer_defaults"`
	HistoricalOnlyKeys    int                          `json:"keys_only_in_historical_source"`
	GeometryDifferences   []SettingDelta               `json:"geometry_source_values_replaced"`
	ObjectOverrides       map[string]any               `json:"historical_object_overrides,omitempty"`
	HistoricalMetadata    *HistoricalMetadataEvidence  `json:"historical_metadata,omitempty"`
	ModelSettingEntries   []ModelSettingClassification `json:"model_setting_classification,omitempty"`
	NotReconstructable    []string                     `json:"not_reconstructable"`
	ManualChangeCandidate []string                     `json:"manual_change_candidates"`
	Classification        string                       `json:"classification"`
}

type ReconstructPlan struct {
	Merge     *MergePlan         `json:"merge"`
	Settings  *SettingsEvidence  `json:"settings_evidence"`
	Filaments []FilamentMapEntry `json:"filament_mapping"`
	Blockers  []string           `json:"blockers"`
	Warnings  []string           `json:"warnings"`
}

var historicalRequiredKeys = []string{"printer_settings_id", "print_settings_id", "layer_height", "nozzle_diameter", "filament_settings_id", "printable_area", "printable_height", "curr_bed_type"}

// Keys describing placement of the geometry rather than a print parameter.
var placementKeys = map[string]bool{"wipe_tower_x": true, "wipe_tower_y": true}

// Keys that never prove a print difference.
var volatileKeys = map[string]bool{"version": true, "bambu_version": true, "gcode_flavor_version": true}

type ModelSettingClassification struct {
	Source         string `json:"source"`
	ObjectID       string `json:"object_id"`
	Scope          string `json:"scope"`
	Key            string `json:"key"`
	Classification string `json:"classification"`
	Reason         string `json:"reason"`
}

var modelMetadataKeys = map[string]bool{
	"name": true, "uuid": true, "source_file": true, "source_object_id": true,
	"source_volume_id": true,
}

var modelGeometryKeys = map[string]bool{
	"matrix": true, "source_offset_x": true, "source_offset_y": true, "source_offset_z": true,
}

func firstString(cfg map[string]json.RawMessage, key string, i int) string {
	v, ok := stringArray(cfg, key)
	if ok && i >= 0 && i < len(v) {
		return v[i]
	}
	return ""
}

func gcodePlateNumbers(p *ProjectArchive) []int {
	var out []int
	for name := range p.members {
		var n int
		if _, err := fmt.Sscanf(name, "Metadata/plate_%d.gcode", &n); err == nil && name == fmt.Sprintf("Metadata/plate_%d.gcode", n) {
			out = append(out, n)
		}
	}
	sort.Ints(out)
	return out
}

// inspectHistoricalSettings reads the settings source without requiring a
// standard build structure.
func inspectHistoricalSettings(data []byte) (*ProjectArchive, map[string]json.RawMessage, *SettingsEvidence, error) {
	// The generic reader is used on purpose: no [Content_Types].xml or build
	// structure is required, only a valid and bounded ZIP.
	p, err := readArchive(data)
	if err != nil {
		return nil, nil, nil, err
	}
	if err = p.Verify(); err != nil {
		return nil, nil, nil, err
	}
	cfg, err := ReadProjectConfig(p)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("settings source has no readable %s: %w", ProjectSettingsMember, err)
	}
	for _, key := range historicalRequiredKeys {
		if cfg[key] == nil || strings.TrimSpace(string(cfg[key])) == "null" {
			return nil, nil, nil, fmt.Errorf("settings source lacks required setting %q", key)
		}
	}
	ev := &SettingsEvidence{GCodePlates: []int{}, GCodeDeviations: []SettingDelta{}, GeometryOnlyKeys: []string{}, GeometryDifferences: []SettingDelta{},
		NotReconstructable: []string{}, ManualChangeCandidate: []string{}, StoredKeys: len(cfg)}
	for name := range p.members {
		if strings.HasPrefix(name, "Metadata/") && !strings.HasSuffix(name, "/") {
			ev.Members = append(ev.Members, name)
		}
	}
	sort.Strings(ev.Members)
	return p, cfg, ev, nil
}

const independentSupportHeight = "independent_support_layer_height"

func classifyAgainstGCode(data []byte, p *ProjectArchive, cfg map[string]json.RawMessage, ev *SettingsEvidence) (json.RawMessage, error) {
	ev.GCodePlates = gcodePlateNumbers(p)
	canonical := make(map[string]bool, len(ev.GCodePlates))
	for _, plate := range ev.GCodePlates {
		canonical[fmt.Sprintf("Metadata/plate_%d.gcode", plate)] = true
	}
	var unchecked []string
	for _, name := range sortedArchiveMembers(p) {
		lower := strings.ToLower(name)
		if !canonical[name] && (strings.HasSuffix(lower, ".gcode") || strings.HasSuffix(lower, ".gcode.gz")) {
			unchecked = append(unchecked, name)
			ev.NotReconstructable = append(ev.NotReconstructable, fmt.Sprintf("embedded G-code member %q has an unsupported name or compression and was not checked", name))
		}
	}
	if len(ev.GCodePlates) == 0 {
		ev.NotReconstructable = append(ev.NotReconstructable, "no supported embedded plate G-code: stored settings cannot be confirmed as the settings actually used for the print")
		ev.Classification = "stored_settings_only"
		return nil, nil
	}
	// A key is confirmed only when every embedded plate G-code records it with
	// the stored value; an unreadable plate or a missing value never confirms.
	confirms := map[string]int{}
	deviating := map[string]SettingDelta{}
	stored, typed := supportHeightBool(configText(cfg[independentSupportHeight]))
	agree := 0
	for _, plate := range ev.GCodePlates {
		gcode, err := PlateGcode(data, plate)
		if err != nil {
			ev.NotReconstructable = append(ev.NotReconstructable, fmt.Sprintf("plate %d G-code unreadable: %v", plate, err))
			continue
		}
		if typed {
			// The generic comparison is evidence only (it can report a
			// last-seen value). A write requires one complete, unambiguous block.
			occurrences := 0
			var differentValue string
			complete := visitGCodeConfigValues(gcode, independentSupportHeight, func(value string) {
				occurrences++
				recorded, ok := supportHeightBool(value)
				if ok && recorded != stored {
					differentValue = value
				}
			})
			if differentValue != "" {
				if complete && occurrences == 1 {
					agree++
				}
				deviating[independentSupportHeight] = SettingDelta{
					Key: independentSupportHeight, Historical: configText(cfg[independentSupportHeight]), Other: differentValue,
				}
			}
		}
		block := GCodeConfigBlock(gcode)
		if len(block) == 0 {
			ev.NotReconstructable = append(ev.NotReconstructable, fmt.Sprintf("plate %d G-code has no CONFIG_BLOCK", plate))
			continue
		}
		for key, raw := range cfg {
			if volatileKeys[key] {
				continue
			}
			used, ok := block[key]
			if !ok {
				continue
			}
			equal, normalization := sameEvidenceConfigValue(key, evidenceConfigText(key, raw), used)
			if equal {
				if normalization != "" {
					ev.GCodeNormalizations = append(ev.GCodeNormalizations, key+":"+normalization)
				}
				confirms[key]++
				continue
			}
			deviating[key] = SettingDelta{Key: key, Historical: configText(raw), Other: used}
		}
	}
	unanimousOverride := len(unchecked) == 0 && agree == len(ev.GCodePlates)
	for key := range cfg {
		if volatileKeys[key] {
			continue
		}
		switch {
		case deviating[key].Key != "":
		case len(unchecked) == 0 && confirms[key] == len(ev.GCodePlates):
			ev.GCodeProven++
		default:
			ev.NotInGCode++
		}
	}
	for _, d := range deviating {
		ev.GCodeDeviations = append(ev.GCodeDeviations, d)
		if d.Key != independentSupportHeight || !unanimousOverride {
			ev.ManualChangeCandidate = append(ev.ManualChangeCandidate, d.Key)
		}
	}
	sort.Slice(ev.GCodeDeviations, func(i, j int) bool { return ev.GCodeDeviations[i].Key < ev.GCodeDeviations[j].Key })
	sort.Strings(ev.GCodeNormalizations)
	normalizations := ev.GCodeNormalizations[:0]
	for _, normalization := range ev.GCodeNormalizations {
		if len(normalizations) == 0 || normalizations[len(normalizations)-1] != normalization {
			normalizations = append(normalizations, normalization)
		}
	}
	ev.GCodeNormalizations = normalizations
	sort.Strings(ev.ManualChangeCandidate)
	switch {
	case len(ev.GCodeDeviations) > 0:
		ev.Classification = "stored_settings_deviate_from_gcode"
	case ev.NotInGCode > 0:
		ev.Classification = "stored_settings_partly_confirmed_by_gcode"
	default:
		ev.Classification = "stored_settings_confirmed_by_gcode"
	}
	ev.NotReconstructable = append(ev.NotReconstructable, "manual changes made on the printer or after slicing, calibration state and the exact slicer version cannot be recovered from a 3MF")
	if unanimousOverride {
		raw := cfg[independentSupportHeight]
		value := "0"
		if !stored {
			value = "1"
		}
		switch strings.TrimSpace(string(raw))[0] {
		case '"':
			raw = json.RawMessage(strconv.Quote(value))
		case 't', 'f':
			raw = json.RawMessage(strconv.FormatBool(!stored))
		default:
			raw = json.RawMessage(value)
		}
		ev.AppliedGCodeSettings = []SettingDelta{{Key: independentSupportHeight, Historical: configText(cfg[independentSupportHeight]), Other: configText(raw)}}
		return raw, nil
	}
	if deviating[independentSupportHeight].Key != "" {
		if len(unchecked) > 0 {
			return nil, fmt.Errorf("%s differs from stored settings but historical G-code member %q was not checked (%d unchecked)", independentSupportHeight, unchecked[0], len(unchecked))
		}
		return nil, fmt.Errorf("%s differs from stored settings but is not a supported, unanimous boolean in all historical G-code plates", independentSupportHeight)
	}
	return nil, nil
}

func supportHeightBool(value string) (bool, bool) {
	switch value {
	case "1", "true":
		return true, true
	case "0", "false":
		return false, true
	default:
		return false, false
	}
}

func archiveObjectModel(p *ProjectArchive) (ModelSettings, error) {
	raw, err := p.Read(ModelSettingsMember)
	if err != nil {
		return ModelSettings{}, err
	}
	return ParseModelSettings(raw)
}

func sameOverrides(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || !SameConfigValue(v, w) {
			return false
		}
	}
	return true
}

// objectMappingBlockers never applies object-level overrides implicitly:
// historical objects with overrides require an explicit mapping, and
// differences between mapped objects are reported as blockers unless the
// caller accepts that the geometry source's overrides are retained.
var filamentReferenceKeys = map[string]bool{"extruder": true, "support_filament": true, "support_interface_filament": true}

// settingInventory lists every object and part metadata entry that is a
// print setting. It is deliberately broader than the editing allowlist: any
// key that is also a project setting counts, so unsupported overrides are
// reported instead of silently omitted.
func classifyModelSetting(key string, known map[string]json.RawMessage) (string, string) {
	switch {
	case modelMetadataKeys[key]:
		return "metadata", "identity or provenance attribute; preserved but not a slicer override"
	case modelGeometryKeys[key]:
		return "geometry", "transform or source-placement attribute; preserved but not a slicer override"
	case key == "extruder":
		return "filament_assignment", "index-dependent model filament reference; audited and remapped"
	case filamentReferenceKeys[key]:
		return "slicer_override", "support filament selection; audited as a print override and remapped"
	case IsProcessSetting(key) || IsFilamentSetting(key) || known[key] != nil:
		return "slicer_override", "known project setting recorded at object or part scope"
	default:
		return "unknown", "not recognized as metadata, geometry, filament assignment or slicer override"
	}
}

func settingInventory(source string, model ModelSettings, known map[string]json.RawMessage, plan *ReconstructPlan) map[string]map[string]string {
	out := map[string]map[string]string{}
	for _, object := range model.Objects {
		entries := map[string]string{}
		for key, value := range object.Settings {
			kind, reason := classifyModelSetting(key, known)
			plan.Settings.ModelSettingEntries = append(plan.Settings.ModelSettingEntries, ModelSettingClassification{
				Source: source, ObjectID: object.ID, Scope: "object", Key: key, Classification: kind, Reason: reason,
			})
			if kind == "unknown" {
				plan.Settings.NotReconstructable = append(plan.Settings.NotReconstructable, fmt.Sprintf("%s object %s metadata %q has an unknown role and is preserved only if it comes from the geometry source", source, object.ID, key))
			}
			if kind == "slicer_override" || kind == "filament_assignment" {
				entries[key] = value
			}
		}
		keys := partOccurrenceKeys(object.Parts)
		for i, part := range object.Parts {
			for key, value := range part.Settings {
				kind, reason := classifyModelSetting(key, known)
				plan.Settings.ModelSettingEntries = append(plan.Settings.ModelSettingEntries, ModelSettingClassification{
					Source: source, ObjectID: object.ID, Scope: "part/" + keys[i], Key: key, Classification: kind, Reason: reason,
				})
				if kind == "unknown" {
					plan.Settings.NotReconstructable = append(plan.Settings.NotReconstructable, fmt.Sprintf("%s object %s part %s metadata %q has an unknown role and is preserved only if it comes from the geometry source", source, object.ID, part.ID, key))
				}
				if (kind == "slicer_override" || kind == "filament_assignment") && (key != "extruder" || object.Settings[key] != value) {
					entries["part/"+keys[i]+"/"+key] = value
				}
			}
		}
		if len(entries) > 0 {
			out[object.ID] = entries
		}
	}
	return out
}

// toHistoricalNamespace rewrites geometry filament references to the
// historical filament positions they will have in the result.
func toHistoricalNamespace(entries map[string]string, mapping []int) map[string]string {
	out := make(map[string]string, len(entries))
	for key, value := range entries {
		name := key[strings.LastIndex(key, "/")+1:]
		if n, err := strconv.Atoi(value); filamentReferenceKeys[name] && err == nil && n > 0 && n < len(mapping) && mapping[n] > 0 {
			value = strconv.Itoa(mapping[n])
		}
		out[key] = value
	}
	return out
}

// plateBlockers audits plate-scoped settings of the selected geometry plates,
// which the merge pipeline retains and which take precedence over the global
// historical value.
func plateBlockers(src mergeSource, hist map[string]json.RawMessage, accept bool, plan *ReconstructPlan) []string {
	var blockers []string
	for _, plate := range src.layout.Plates {
		if _, selected := src.plates[plate.ID]; !selected {
			continue
		}
		for key, value := range plate.Settings {
			global := key
			switch key {
			case "bed_type":
				if value == "" || value == "Default Plate" {
					continue
				}
				global = "curr_bed_type"
			default:
				if hist[key] == nil {
					continue
				}
			}
			if hist[global] != nil && SameProcessConfigValue(global, evidenceConfigText(global, hist[global]), value) {
				continue
			}
			msg := fmt.Sprintf("geometry plate %d sets %s=%q, which overrides the historical %s; the historical plate correspondence cannot be established", plate.ID, key, value, global)
			if accept {
				plan.Warnings = append(plan.Warnings, msg)
			} else {
				blockers = append(blockers, msg+"; set accept_untransferred_object_overrides to keep the geometry plate setting")
			}
		}
	}
	return blockers
}

func objectMappingBlockers(req ReconstructRequest, src mergeSource, histArchive *ProjectArchive, histModel ModelSettings, histMeta *HistoricalMetadataEvidence, plan *ReconstructPlan, hist map[string]json.RawMessage, mapping []int) []string {
	if histMeta.modelSettingsError != nil {
		return []string{fmt.Sprintf("historical %s failed strict parsing; overrides cannot be audited safely: %v", ModelSettingsMember, histMeta.modelSettingsError)}
	}
	geomModel, err := archiveObjectModel(src.archive)
	if err != nil {
		return []string{fmt.Sprintf("geometry %s cannot be audited safely: %v", ModelSettingsMember, err)}
	}
	histOv := map[string]map[string]string{}
	histOK := histMeta.ModelSettingsHasObjects && len(histModel.Objects) > 0
	var blockers []string
	if histOK {
		histOv = settingInventory("settings_source", histModel, hist, plan)
	} else {
		plan.Settings.NotReconstructable = append(plan.Settings.NotReconstructable, "historical model_settings.config has no object records: historical object-level overrides cannot be recovered")
	}
	geomOv := settingInventory("geometry_source", geomModel, src.cfg, plan)
	histNames, geomNames := map[string]string{}, map[string]string{}
	for _, o := range histModel.Objects {
		histNames[o.ID] = o.Settings["name"]
	}
	for _, o := range geomModel.Objects {
		geomNames[o.ID] = o.Settings["name"]
	}
	if !histMeta.ModelSettingsHasObjects {
		for _, object := range histMeta.Objects {
			if object.Classification == "verified" && object.IdentifyID != "" {
				histNames[object.IdentifyID] = object.Name
			}
		}
	}
	byHist, byGeom := map[int]int{}, map[int]int{}
	requestedMappings := append([]ObjectMapping{}, req.Objects...)
	explicitHist, explicitGeom := map[int]bool{}, map[int]bool{}
	for _, explicit := range req.Objects {
		explicitHist[explicit.HistoricalObject] = true
		explicitGeom[explicit.GeometryObject] = true
	}
	if !histMeta.ModelSettingsHasObjects {
		for _, automatic := range deriveHistoricalObjectMappings(histMeta, geomNames, func(id int) bool { return src.objects[id] }) {
			covered := explicitHist[automatic.HistoricalObject] || explicitGeom[automatic.GeometryObject]
			if !covered {
				requestedMappings = append(requestedMappings, automatic)
				continue
			}
			for i := range histMeta.Objects {
				if histMeta.Objects[i].IdentifyID == fmt.Sprint(automatic.HistoricalObject) {
					histMeta.Objects[i].MappedGeometryObject = 0
					histMeta.Objects[i].MappingBasis = "automatic correspondence not applied because an explicit mapping covers one endpoint"
				}
			}
		}
	}
	for _, m := range requestedMappings {
		_, hOK := histNames[fmt.Sprint(m.HistoricalObject)]
		_, gOK := geomNames[fmt.Sprint(m.GeometryObject)]
		if !hOK || !gOK || !src.objects[m.GeometryObject] {
			blockers = append(blockers, fmt.Sprintf("object mapping %d -> %d refers to an unknown historical object or an unselected geometry object", m.GeometryObject, m.HistoricalObject))
			continue
		}
		if byHist[m.HistoricalObject] != 0 || byGeom[m.GeometryObject] != 0 {
			blockers = append(blockers, fmt.Sprintf("object mapping for geometry %d / historical %d is ambiguous or duplicated", m.GeometryObject, m.HistoricalObject))
			continue
		}
		byHist[m.HistoricalObject], byGeom[m.GeometryObject] = m.GeometryObject, m.HistoricalObject
	}
	summary := map[string]any{}
	ids := make([]string, 0, len(histOv))
	for id := range histOv {
		ids = append(ids, id)
	}
	for hid, gid := range byHist {
		if id := fmt.Sprint(hid); histOv[id] == nil && geomOv[fmt.Sprint(gid)] != nil {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		var hid int
		fmt.Sscan(id, &hid)
		g, mapped := byHist[hid]
		entry := map[string]any{"name": histNames[id], "overrides": histOv[id], "mapped_geometry_object": g, "transferred": false}
		summary[id] = entry
		if !mapped {
			var candidates []string
			for gid, name := range geomNames {
				if name != "" && name == histNames[id] && src.objects[atoiOrZero(gid)] {
					candidates = append(candidates, gid)
				}
			}
			sort.Strings(candidates)
			entry["name_match_candidates_not_applied"] = candidates
			if !req.AcceptObject {
				blockers = append(blockers, fmt.Sprintf("historical object %s carries object-level overrides and has no explicit mapping; map it or set accept_untransferred_object_overrides", id))
			}
			continue
		}
		geomEntries := toHistoricalNamespace(geomOv[fmt.Sprint(g)], mapping)
		if !histOK && len(geomEntries) > 0 {
			assignments := map[string]string{}
			conflictingOverrides, matchingOverrides := map[string]string{}, map[string]string{}
			for key, value := range geomEntries {
				name := key[strings.LastIndex(key, "/")+1:]
				if name == "extruder" {
					assignments[key] = value
				} else if hist[name] != nil && SameProcessConfigValue(name, evidenceConfigText(name, hist[name]), value) {
					matchingOverrides[key] = value
				} else {
					conflictingOverrides[key] = value
				}
			}
			entry["geometry_filament_assignments"] = assignments
			if len(matchingOverrides) > 0 {
				entry["geometry_overrides_matching_historical_global"] = matchingOverrides
			}
			if len(conflictingOverrides) > 0 {
				entry["geometry_overrides"] = conflictingOverrides
				msg := fmt.Sprintf("historical object %s has no recoverable object-level override record, so geometry object %d print overrides cannot be verified", id, g)
				if req.AcceptObject {
					plan.Warnings = append(plan.Warnings, msg)
				} else {
					blockers = append(blockers, msg+"; provide a settings source with object records or reconstruct the override evidence first")
				}
			} else {
				entry["transferred"] = "geometry_overrides_equal_historical_global"
			}
			continue
		}
		if !sameOverrides(histOv[id], geomEntries) {
			entry["geometry_overrides"] = geomEntries
			if !req.AcceptObject {
				blockers = append(blockers, fmt.Sprintf("historical object %s overrides differ from geometry object %d; object overrides are not transferred, set accept_untransferred_object_overrides to keep the geometry overrides", id, g))
			}
		} else if !histOK {
			entry["transferred"] = "no_object_overrides_present_in_either_source"
		} else {
			entry["transferred"] = "identical_in_geometry_source"
		}
	}
	// Selected geometry objects without a mapping keep their overrides, which
	// shadow the historical global value without an established correspondence.
	gids := make([]string, 0, len(geomOv))
	for gid := range geomOv {
		gids = append(gids, gid)
	}
	sort.Strings(gids)
	for _, gid := range gids {
		if !src.objects[atoiOrZero(gid)] || byGeom[atoiOrZero(gid)] != 0 {
			continue
		}
		keys := make([]string, 0)
		for key, value := range toHistoricalNamespace(geomOv[gid], mapping) {
			name := key[strings.LastIndex(key, "/")+1:]
			global := hist[name]
			if name == "extruder" || (global == nil && !filamentReferenceKeys[name]) ||
				(global != nil && SameProcessConfigValue(name, evidenceConfigText(name, global), value)) {
				continue
			}
			keys = append(keys, name+"="+value)
		}
		if len(keys) == 0 {
			continue
		}
		sort.Strings(keys)
		msg := fmt.Sprintf("geometry object %s overrides historical global values without a mapped historical object (%s)", gid, strings.Join(keys, ", "))
		if req.AcceptObject {
			plan.Warnings = append(plan.Warnings, msg)
		} else {
			blockers = append(blockers, msg+"; map the object or set accept_untransferred_object_overrides")
		}
	}
	blockers = append(blockers, historicalSidecarBlockers(req, histArchive, histModel, histMeta, hist, plan)...)
	if len(summary) > 0 {
		plan.Settings.ObjectOverrides = summary
		if req.AcceptObject {
			plan.Warnings = append(plan.Warnings, "historical object-level overrides were not transferred; geometry source overrides are retained")
		}
	}
	return blockers
}

// historicalSidecarBlockers reports historical plate overrides and height
// range settings. Neither is transferred, and plate or object IDs alone do not
// establish a correspondence with the geometry source.
func historicalSidecarBlockers(req ReconstructRequest, histArchive *ProjectArchive, histModel ModelSettings, histMeta *HistoricalMetadataEvidence, hist map[string]json.RawMessage, plan *ReconstructPlan) []string {
	found := append([]string(nil), histMeta.plateMetadataIssues...)
	for _, plate := range histModel.Plates {
		id := plate.Settings["plater_id"]
		for key, value := range plate.Settings {
			global := key
			switch key {
			case "bed_type":
				if value == "" || value == "Default Plate" {
					continue
				}
				global = "curr_bed_type"
			case "plater_id", "plater_name", "locked", "filament_map_mode", "filament_maps", "thumbnail_file", "top_file", "pick_file", "pattern_bbox_file", "gcode_file":
				continue
			default:
				if hist[key] == nil {
					continue
				}
			}
			if hist[global] != nil && SameProcessConfigValue(global, evidenceConfigText(global, hist[global]), value) {
				continue
			}
			found = append(found, fmt.Sprintf("historical plate %s overrides %s=%q over the global value", id, key, value))
		}
	}
	const rangesMember = "Metadata/layer_config_ranges.xml"
	raw, err := histArchive.Read(rangesMember)
	if err != nil && histArchive.members[rangesMember] != nil {
		found = append(found, fmt.Sprintf("historical %s is present but unreadable (%v); its height range settings are unknown", rangesMember, err))
	}
	if err == nil {
		var doc struct {
			Objects []struct {
				ID     string `xml:"id,attr"`
				Ranges []struct {
					Options []struct {
						Key string `xml:"opt_key,attr"`
					} `xml:"option"`
				} `xml:"range"`
			} `xml:"object"`
		}
		if err := decodeEvidenceXML(raw, "objects", &doc); err != nil {
			found = append(found, fmt.Sprintf("historical %s is unreadable: %v", rangesMember, err))
		} else {
			for _, object := range doc.Objects {
				for _, r := range object.Ranges {
					for _, option := range r.Options {
						found = append(found, fmt.Sprintf("historical object %s height range sets %s", object.ID, option.Key))
					}
				}
			}
		}
	}
	sort.Strings(found)
	var blockers []string
	for _, msg := range found {
		if req.AcceptObject {
			plan.Warnings = append(plan.Warnings, msg+"; not transferred")
		} else {
			blockers = append(blockers, msg+"; it is not transferred, set accept_untransferred_object_overrides to proceed")
		}
	}
	return blockers
}

func atoiOrZero(s string) int {
	var n int
	fmt.Sscan(s, &n)
	return n
}

func filamentMapping(geom, hist map[string]json.RawMessage, requested []int, ev *SettingsEvidence) ([]int, []FilamentMapEntry, []string) {
	var blockers []string
	profiles, ok := stringArray(geom, "filament_settings_id")
	histProfiles, hok := stringArray(hist, "filament_settings_id")
	if !ok || !hok || len(profiles) == 0 || len(profiles) > 32 || len(histProfiles) == 0 || len(histProfiles) > 32 {
		return nil, nil, []string{"both sources need 1–32 embedded filament positions"}
	}
	n, m := len(profiles), len(histProfiles)
	mapping := make([]int, n+1)
	basis := "explicit"
	switch {
	case len(requested) > 0:
		if len(requested) != n {
			return nil, nil, []string{fmt.Sprintf("filament_mapping needs one entry per geometry position (%d)", n)}
		}
		copy(mapping[1:], requested)
	case n == m:
		keys := mergeKeys([]map[string]json.RawMessage{hist, geom})
		if mapped, err := matchMergeFilaments(hist, geom, keys, n); err == nil {
			mapping, basis = mapped, "identical_full_profiles"
		} else {
			blockers = append(blockers, "geometry and historical filament tables differ and no unique identical full profile match exists ("+err.Error()+"); provide filament_mapping explicitly")
		}
	default:
		blockers = append(blockers, fmt.Sprintf("filament tables have different widths (%d geometry, %d historical); provide filament_mapping explicitly", n, m))
	}
	seen := map[int]bool{}
	for g := 1; g <= n; g++ {
		to := mapping[g]
		if to < 0 || to > m {
			blockers = append(blockers, fmt.Sprintf("geometry filament %d maps to invalid historical position %d", g, to))
			continue
		}
		if to != 0 && seen[to] {
			blockers = append(blockers, fmt.Sprintf("historical filament %d is the target of several geometry filaments; this would merge profiles", to))
		}
		seen[to] = true
	}
	if len(blockers) > 0 {
		return nil, nil, blockers
	}
	var entries []FilamentMapEntry
	for g := 1; g <= n; g++ {
		e := FilamentMapEntry{GeometryPosition: g, HistoricalPosition: mapping[g], GeometryProfile: profiles[g-1],
			GeometryColor: firstString(geom, "filament_colour", g-1), Basis: basis}
		if mapping[g] == 0 {
			e.Basis, e.Note = "unmapped", "must be unused by the selected geometry; use of it blocks the result"
		} else {
			e.HistoricalProfile, e.HistoricalColor = histProfiles[mapping[g]-1], firstString(hist, "filament_colour", mapping[g]-1)
			if e.GeometryColor != "" && e.HistoricalColor != "" && !strings.EqualFold(e.GeometryColor, e.HistoricalColor) {
				e.Note = "colour differs; the historical colour is kept"
			}
		}
		entries = append(entries, e)
	}
	return mapping, entries, blockers
}

// ReconstructProjectWithSettings builds a re-sliceable project whose geometry
// is taken verbatim from the geometry source and whose global settings are the
// historical stored settings. It never invokes a slicer.
func ReconstructProjectWithSettings(req ReconstructRequest) (*ReconstructPlan, []byte, error) {
	plan := &ReconstructPlan{Blockers: []string{}, Warnings: []string{
		"Package and layout preflight do not prove equal toolpaths; compare a re-slice with the historical G-code.",
		"Stored historical project settings are the baseline; supported unanimous G-code overrides are reported separately.",
	}, Filaments: []FilamentMapEntry{}}
	merge := &MergePlan{Sources: make([]MergeSourcePlan, 1), SlicePreflight: "not_run", Warnings: []string{}}
	plan.Merge = merge
	fail := func(format string, args ...any) (*ReconstructPlan, []byte, error) {
		plan.Blockers = append(plan.Blockers, fmt.Sprintf(format, args...))
		return plan, nil, nil
	}
	src, reconstruction, err := sourceMergePlan(req.Geometry)
	if err != nil {
		return fail("geometry source: %v", err)
	}
	merge.Sources[0].Reconstruction = reconstruction
	var expanded uint64
	for _, members := range []map[string]*zip.File{src.archive.members} {
		for _, f := range members {
			expanded += f.UncompressedSize64
		}
	}
	if err := checkMergeExpanded(expanded); err != nil {
		return fail("%v", err)
	}
	histArchive, hist, ev, err := inspectHistoricalSettings(req.Settings)
	if err != nil {
		return fail("settings source: %v", err)
	}
	plan.Settings = ev
	historicalModel, historicalMetadata := inspectHistoricalMetadata(req.Settings, histArchive)
	ev.HistoricalMetadata = historicalMetadata
	for _, message := range historicalMetadata.Ambiguous {
		ev.NotReconstructable = append(ev.NotReconstructable, "ambiguous historical identity evidence: "+message)
	}
	ev.NotReconstructable = append(ev.NotReconstructable, historicalMetadata.NotReconstructable...)
	supportHeight, err := classifyAgainstGCode(req.Settings, histArchive, hist, ev)
	if err != nil {
		return fail("%v", err)
	}
	geom := src.cfg
	for _, key := range mergeKeys([]map[string]json.RawMessage{hist, geom}) {
		switch {
		case hist[key] == nil && geom[key] != nil && !placementKeys[key]:
			ev.GeometryOnlyKeys = append(ev.GeometryOnlyKeys, key)
		case geom[key] == nil && hist[key] != nil:
			ev.HistoricalOnlyKeys++
		case geom[key] != nil && hist[key] != nil && !equalJSON(geom[key], hist[key]) && !placementKeys[key] && !volatileKeys[key]:
			ev.GeometryDifferences = append(ev.GeometryDifferences, SettingDelta{key, configText(hist[key]), configText(geom[key])})
		}
	}
	sort.Strings(ev.GeometryOnlyKeys)
	sort.Slice(ev.GeometryDifferences, func(i, j int) bool { return ev.GeometryDifferences[i].Key < ev.GeometryDifferences[j].Key })
	if len(ev.GeometryOnlyKeys) > 0 {
		plan.Warnings = append(plan.Warnings, fmt.Sprintf("%d settings exist only in the geometry source and are not carried over; Bambu Studio applies its defaults", len(ev.GeometryOnlyKeys)))
	}
	for _, key := range []string{"printer_settings_id", "nozzle_diameter", "layer_height", "printable_area"} {
		if !equalJSON(hist[key], geom[key]) {
			plan.Warnings = append(plan.Warnings, fmt.Sprintf("%s differs between geometry and settings source; the historical value is used", key))
		}
	}
	mapping, entries, blockers := filamentMapping(geom, hist, req.Filaments, ev)
	plan.Filaments = entries
	if len(blockers) > 0 {
		plan.Blockers = append(plan.Blockers, blockers...)
		return plan, nil, nil
	}
	cfg := make(map[string]json.RawMessage, len(hist))
	for k, v := range hist {
		cfg[k] = v
	}
	if supportHeight != nil {
		cfg[independentSupportHeight] = supportHeight
	}
	blockers = objectMappingBlockers(req, src, histArchive, historicalModel, historicalMetadata, plan, cfg, mapping)
	blockers = append(blockers, plateBlockers(src, cfg, req.AcceptObject, plan)...)
	if len(blockers) > 0 {
		plan.Blockers = append(plan.Blockers, blockers...)
		return plan, nil, nil
	}
	for key := range placementKeys {
		if geom[key] != nil {
			cfg[key] = geom[key]
		} else {
			delete(cfg, key)
		}
	}
	if hist["wipe_tower_x"] != nil && !equalJSON(hist["wipe_tower_x"], cfg["wipe_tower_x"]) {
		plan.Warnings = append(plan.Warnings, "prime tower positions come from the geometry source; historical positions are not applied")
	}
	if _, ok := rectangularBed(cfg["printable_area"]); !ok {
		return fail("settings source needs a supported rectangular printable area")
	}
	sources := []mergeSource{src}
	targets, occupancy, err := assignMergePlates(sources, req.PlateNames, merge)
	if err != nil {
		return fail("%v", err)
	}
	merge.Sources[0].Filaments = mapping[1:]
	merge.Sources[0].FilamentCompatibility = "explicit_historical_mapping"
	merge.IdenticalSettings = nil
	out, data, err := composeVerifiedMerge(merge, sources, targets, occupancy, cfg, true)
	plan.Merge = out
	if err != nil {
		return nil, nil, err
	}
	if out.Blocker != "" {
		plan.Blockers = append(plan.Blockers, out.Blocker)
	}
	return plan, data, nil
}
