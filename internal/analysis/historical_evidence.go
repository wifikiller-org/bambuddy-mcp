package analysis

import (
	jsonv2 "encoding/json/v2"
	"encoding/xml"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

type HistoricalObjectEvidence struct {
	IdentifyID               string   `json:"identify_id"`
	Name                     string   `json:"name,omitempty"`
	PlateID                  int      `json:"plate_id"`
	RuntimeObjectID          int      `json:"plate_json_object_id,omitempty"`
	GCodeOccurrences         int      `json:"gcode_object_id_occurrences"`
	Classification           string   `json:"classification"`
	Basis                    []string `json:"basis"`
	GeometryObjectCandidates []int    `json:"geometry_object_candidates,omitempty"`
	MappedGeometryObject     int      `json:"mapped_geometry_object,omitempty"`
	MappingBasis             string   `json:"mapping_basis,omitempty"`
}

type HistoricalMetadataSource struct {
	Member         string `json:"member"`
	Classification string `json:"classification"`
	Detail         string `json:"detail"`
}

type HistoricalMetadataEvidence struct {
	ModelSettingsHasObjects bool                       `json:"model_settings_has_objects"`
	Sources                 []HistoricalMetadataSource `json:"sources"`
	Objects                 []HistoricalObjectEvidence `json:"objects"`
	Ambiguous               []string                   `json:"ambiguous,omitempty"`
	NotReconstructable      []string                   `json:"not_reconstructable,omitempty"`
	plateMetadataIssues     []string
}

type historicalPlateObject struct {
	ID   int       `json:"id"`
	Name string    `json:"name"`
	Area float64   `json:"area"`
	Box  []float64 `json:"bbox"`
}

type historicalPlateJSON struct {
	Objects []historicalPlateObject `json:"bbox_objects"`
}

type historicalPlateIndex struct {
	byName   map[string][]int
	idCounts map[int]int
}

func readHistoricalModelSettings(p *ProjectArchive) (ModelSettings, bool, error) {
	raw, err := p.Read(ModelSettingsMember)
	if err != nil {
		return ModelSettings{}, false, err
	}
	model, err := ParseModelSettings(raw)
	if err == nil {
		return model, true, nil
	}
	// Historical G-code exports can retain valid plate metadata while omitting
	// every <object>. Parse that evidence without pretending that a build
	// structure or object override exists.
	model = ModelSettings{}
	if err = xml.Unmarshal(raw, &model); err != nil {
		return model, false, err
	}
	if len(model.Objects) > 0 {
		return model, false, fmt.Errorf("model settings contain object records but failed strict parsing")
	}
	return model, false, nil
}

func auditHistoricalPlateMetadata(model *ModelSettings) []string {
	var issues []string
	for i := range model.Plates {
		plate := &model.Plates[i]
		settings, duplicates := unambiguousMetadata(plate.Metadata)
		plate.Settings = settings
		for _, key := range duplicates {
			issues = append(issues, fmt.Sprintf("historical %s plate record %d has ambiguous duplicate metadata key %q", ModelSettingsMember, i+1, key))
		}
		for j := range plate.Instances {
			instance := &plate.Instances[j]
			settings, duplicates := unambiguousMetadata(instance.Metadata)
			instance.Settings = settings
			for _, key := range duplicates {
				issues = append(issues, fmt.Sprintf("historical %s plate record %d instance record %d has ambiguous duplicate metadata key %q", ModelSettingsMember, i+1, j+1, key))
			}
		}
	}
	return issues
}

// ReadInspectableModelSettings keeps the strict model reader for editing and
// geometry operations, but exposes plate and object identity evidence for
// sliced historical exports whose build no longer contains model objects.
func ReadInspectableModelSettings(data []byte) (ModelSettings, error) {
	model, err := ReadModelSettings(data)
	if err == nil {
		return model, nil
	}
	p, archiveErr := readArchive(data)
	if archiveErr != nil {
		return model, archiveErr
	}
	model, evidence := inspectHistoricalMetadata(data, p)
	if len(model.Objects) > 0 && !evidence.ModelSettingsHasObjects {
		return model, err
	}
	model.HistoricalMetadata = evidence
	model.ResolutionState = "historical_metadata_evidence_only; standard model build and effective object/part slicer values are unavailable"
	model.ConfigurationWarnings = append(model.ConfigurationWarnings, evidence.NotReconstructable...)
	model.ConfigurationWarnings = append(model.ConfigurationWarnings, evidence.Ambiguous...)
	return model, nil
}

func historicalGCodeObjectCounts(gcode []byte) map[string]int {
	out := map[string]int{}
	for line := range strings.Lines(string(gcode)) {
		line = strings.TrimSpace(line)
		const marker = "; OBJECT_ID:"
		if !strings.HasPrefix(line, marker) {
			continue
		}
		id := strings.TrimSpace(strings.TrimPrefix(line, marker))
		if id != "" {
			if n, err := strconv.Atoi(id); err == nil && n > 0 {
				out[strconv.Itoa(n)]++
			}
		}
	}
	return out
}

func inspectHistoricalMetadata(data []byte, p *ProjectArchive) (ModelSettings, *HistoricalMetadataEvidence) {
	ev := &HistoricalMetadataEvidence{
		Sources:            []HistoricalMetadataSource{},
		Objects:            []HistoricalObjectEvidence{},
		Ambiguous:          []string{},
		NotReconstructable: []string{},
	}
	if _, err := p.Read(ProjectSettingsMember); err == nil {
		ev.Sources = append(ev.Sources, HistoricalMetadataSource{
			Member: ProjectSettingsMember, Classification: "verified",
			Detail: "embedded project settings; reconstruction validates required keys separately",
		})
	}
	model, modelHasObjects, err := readHistoricalModelSettings(p)
	ev.ModelSettingsHasObjects = modelHasObjects
	if err != nil {
		ev.Sources = append(ev.Sources, HistoricalMetadataSource{Member: ModelSettingsMember, Classification: "not_reconstructable", Detail: err.Error()})
		issue := fmt.Sprintf("%s cannot be parsed: %v", ModelSettingsMember, err)
		ev.NotReconstructable = append(ev.NotReconstructable, issue)
		if p.members[ModelSettingsMember] != nil {
			ev.plateMetadataIssues = append(ev.plateMetadataIssues, issue)
		}
	} else {
		detail := "valid plate metadata"
		classification := "verified"
		if modelHasObjects {
			detail = fmt.Sprintf("%d explicit objects and %d plates", len(model.Objects), len(model.Plates))
		} else {
			detail = fmt.Sprintf("%d plate records, but no historical object records", len(model.Plates))
		}
		ev.plateMetadataIssues = auditHistoricalPlateMetadata(&model)
		if len(ev.plateMetadataIssues) > 0 {
			classification = "ambiguous"
			detail += "; repeated plate or instance metadata keys"
			ev.Ambiguous = append(ev.Ambiguous, ev.plateMetadataIssues...)
		}
		ev.Sources = append(ev.Sources, HistoricalMetadataSource{Member: ModelSettingsMember, Classification: classification, Detail: detail})
	}

	labels, err := SlicedObjectLabels(data)
	if err != nil {
		ev.Sources = append(ev.Sources, HistoricalMetadataSource{Member: "Metadata/slice_info.config", Classification: "not_reconstructable", Detail: err.Error()})
		ev.NotReconstructable = append(ev.NotReconstructable, "slice_info object identities are unavailable")
	} else {
		ev.Sources = append(ev.Sources, HistoricalMetadataSource{Member: "Metadata/slice_info.config", Classification: "verified", Detail: fmt.Sprintf("%d sliced plates with object labels", len(labels))})
	}
	plateObjects := map[int]historicalPlateIndex{}
	for name := range p.members {
		var plate int
		if _, err = fmt.Sscanf(name, "Metadata/plate_%d.json", &plate); err != nil || name != fmt.Sprintf("Metadata/plate_%d.json", plate) {
			continue
		}
		raw, readErr := p.Read(name)
		if readErr != nil {
			ev.Sources = append(ev.Sources, HistoricalMetadataSource{Member: name, Classification: "not_reconstructable", Detail: readErr.Error()})
			continue
		}
		var doc historicalPlateJSON
		// JSON v2 rejects duplicate property names instead of taking the last value.
		if readErr = jsonv2.Unmarshal(raw, &doc); readErr != nil {
			ev.Sources = append(ev.Sources, HistoricalMetadataSource{Member: name, Classification: "ambiguous", Detail: readErr.Error()})
			ev.Ambiguous = append(ev.Ambiguous, fmt.Sprintf("%s cannot be used for runtime identity mapping: %v", name, readErr))
			continue
		}
		index := historicalPlateIndex{byName: map[string][]int{}, idCounts: map[int]int{}}
		classification := "verified"
		for _, object := range doc.Objects {
			if object.Name != "" && object.Name != "wipe_tower" {
				index.byName[object.Name] = append(index.byName[object.Name], object.ID)
			}
			index.idCounts[object.ID]++
			if object.ID > 0 && index.idCounts[object.ID] == 2 {
				classification = "ambiguous"
				ev.Ambiguous = append(ev.Ambiguous, fmt.Sprintf("%s repeats runtime object ID %d", name, object.ID))
			}
		}
		plateObjects[plate] = index
		ev.Sources = append(ev.Sources, HistoricalMetadataSource{Member: name, Classification: classification, Detail: fmt.Sprintf("%d bounding-box object records", len(doc.Objects))})
	}

	gcodeObjects := map[int]map[string]int{}
	for _, plate := range gcodePlateNumbers(p) {
		gcode, readErr := PlateGcode(data, plate)
		if readErr != nil {
			ev.Sources = append(ev.Sources, HistoricalMetadataSource{Member: fmt.Sprintf("Metadata/plate_%d.gcode", plate), Classification: "not_reconstructable", Detail: readErr.Error()})
			continue
		}
		ids := historicalGCodeObjectCounts(gcode)
		gcodeObjects[plate] = ids
		ev.Sources = append(ev.Sources, HistoricalMetadataSource{Member: fmt.Sprintf("Metadata/plate_%d.gcode", plate), Classification: "verified", Detail: fmt.Sprintf("%d distinct OBJECT_ID markers", len(ids))})
	}

	seen := map[string]bool{}
	seenByIdentify := map[string]int{}
	for plate, objects := range labels {
		for _, object := range objects {
			key := strconv.Itoa(plate) + "/" + object.IdentifyID
			if seen[key] {
				if first, ok := seenByIdentify[object.IdentifyID]; ok {
					ev.Objects[first].Classification = "ambiguous"
					ev.Objects[first].GeometryObjectCandidates = nil
					ev.Objects[first].MappedGeometryObject = 0
				}
				ev.Ambiguous = append(ev.Ambiguous, fmt.Sprintf("plate %d repeats identify_id %s in slice_info.config", plate, object.IdentifyID))
				continue
			}
			seen[key] = true
			row := HistoricalObjectEvidence{
				IdentifyID: object.IdentifyID, Name: object.Name, PlateID: plate,
				GCodeOccurrences: gcodeObjects[plate][object.IdentifyID],
				Classification:   "derived", Basis: []string{"slice_info.config identify_id and name"},
			}
			if first, duplicate := seenByIdentify[object.IdentifyID]; duplicate {
				row.Classification = "ambiguous"
				ev.Objects[first].Classification = "ambiguous"
				ev.Objects[first].GeometryObjectCandidates = nil
				ev.Objects[first].MappedGeometryObject = 0
				ev.Ambiguous = append(ev.Ambiguous, fmt.Sprintf("identify_id %s is repeated across historical slice_info records", object.IdentifyID))
			}
			if row.GCodeOccurrences > 0 {
				if row.Classification != "ambiguous" {
					row.Classification = "verified"
				}
				row.Basis = append(row.Basis, "matching G-code OBJECT_ID on the same plate")
			} else {
				row.Classification = "ambiguous"
				ev.Ambiguous = append(ev.Ambiguous, fmt.Sprintf("historical identify_id %s on plate %d is not present in that plate's G-code", row.IdentifyID, plate))
			}
			index := plateObjects[plate]
			runtimeMatches := index.byName[object.Name]
			switch len(runtimeMatches) {
			case 1:
				id := runtimeMatches[0]
				if id <= 0 || index.idCounts[id] != 1 {
					row.Classification = "ambiguous"
					ev.Ambiguous = append(ev.Ambiguous, fmt.Sprintf("historical identify_id %s on plate %d matches a missing, invalid or repeated plate JSON runtime object ID %d", row.IdentifyID, plate, id))
				} else {
					row.RuntimeObjectID = id
					row.Basis = append(row.Basis, "unique plate JSON name and runtime object ID on the same plate")
				}
			case 0:
			default:
				row.Classification = "ambiguous"
				ev.Ambiguous = append(ev.Ambiguous, fmt.Sprintf("historical identify_id %s has %d plate JSON objects named %q", row.IdentifyID, len(runtimeMatches), row.Name))
			}
			ev.Objects = append(ev.Objects, row)
			seenByIdentify[object.IdentifyID] = len(ev.Objects) - 1
		}
	}
	for plate, ids := range gcodeObjects {
		for id := range ids {
			key := strconv.Itoa(plate) + "/" + id
			if !seen[key] {
				ev.NotReconstructable = append(ev.NotReconstructable, fmt.Sprintf("G-code plate %d identifies object %s but no slice_info name maps to that ID", plate, id))
			}
		}
	}
	sort.Slice(ev.Sources, func(i, j int) bool { return ev.Sources[i].Member < ev.Sources[j].Member })
	sort.Slice(ev.Objects, func(i, j int) bool {
		if ev.Objects[i].PlateID != ev.Objects[j].PlateID {
			return ev.Objects[i].PlateID < ev.Objects[j].PlateID
		}
		return ev.Objects[i].IdentifyID < ev.Objects[j].IdentifyID
	})
	sort.Strings(ev.Ambiguous)
	sort.Strings(ev.NotReconstructable)
	return model, ev
}

func deriveHistoricalObjectMappings(histEv *HistoricalMetadataEvidence, geomNames map[string]string, selected func(int) bool) []ObjectMapping {
	var out []ObjectMapping
	for i := range histEv.Objects {
		object := &histEv.Objects[i]
		if object.Classification != "verified" || object.RuntimeObjectID == 0 || object.Name == "" {
			continue
		}
		for id, name := range geomNames {
			gid := atoiOrZero(id)
			if selected(gid) && name == object.Name {
				object.GeometryObjectCandidates = append(object.GeometryObjectCandidates, gid)
			}
		}
		sort.Ints(object.GeometryObjectCandidates)
		if len(object.GeometryObjectCandidates) != 1 {
			if len(object.GeometryObjectCandidates) > 1 {
				histEv.Ambiguous = append(histEv.Ambiguous, fmt.Sprintf("historical identify_id %s named %q matches multiple selected geometry objects", object.IdentifyID, object.Name))
				object.Classification = "ambiguous"
			}
			continue
		}
		hid := atoiOrZero(object.IdentifyID)
		if hid <= 0 {
			continue
		}
		object.MappedGeometryObject = object.GeometryObjectCandidates[0]
		object.MappingBasis = "unique selected geometry name plus matching slice_info name, G-code OBJECT_ID and plate JSON name"
		out = append(out, ObjectMapping{GeometryObject: object.MappedGeometryObject, HistoricalObject: hid})
	}
	return out
}
