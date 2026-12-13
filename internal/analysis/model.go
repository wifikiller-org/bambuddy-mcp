package analysis

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

type ModelPart struct {
	ID       string            `xml:"id,attr" json:"id"`
	UUID     string            `xml:"uuid,attr" json:"uuid"`
	Subtype  string            `xml:"subtype,attr" json:"subtype"`
	Metadata []Metadata        `xml:"metadata" json:"-"`
	Settings map[string]string `xml:"-" json:"settings"`
}
type ModelObject struct {
	ID       string            `xml:"id,attr" json:"id"`
	Metadata []Metadata        `xml:"metadata" json:"-"`
	Settings map[string]string `xml:"-" json:"settings"`
	Parts    []ModelPart       `xml:"part" json:"parts"`
}
type ModelPlate struct {
	Metadata  []Metadata        `xml:"metadata" json:"-"`
	Settings  map[string]string `xml:"-" json:"settings"`
	Instances []struct {
		Metadata []Metadata        `xml:"metadata" json:"-"`
		Settings map[string]string `xml:"-" json:"settings"`
	} `xml:"model_instance" json:"instances"`
}
type ModelSettings struct {
	Objects               []ModelObject               `xml:"object" json:"objects"`
	Plates                []ModelPlate                `xml:"plate" json:"plates"`
	SettingProvenance     []ScopedSettingEvidence     `xml:"-" json:"setting_provenance,omitempty"`
	ResolutionState       string                      `xml:"-" json:"resolution_state,omitempty"`
	ConfigurationWarnings []string                    `xml:"-" json:"configuration_warnings,omitempty"`
	HistoricalMetadata    *HistoricalMetadataEvidence `xml:"-" json:"historical_metadata,omitempty"`
}

var errNoModelObjects = errors.New("no model objects")

func unambiguousMetadata(entries []Metadata) (map[string]string, []string) {
	values := make(map[string]string, len(entries))
	duplicates := map[string]bool{}
	var keys []string
	for _, entry := range entries {
		if entry.Key == "" || duplicates[entry.Key] {
			continue
		}
		if _, seen := values[entry.Key]; seen {
			delete(values, entry.Key)
			duplicates[entry.Key] = true
			keys = append(keys, entry.Key)
		} else {
			values[entry.Key] = entry.Value
		}
	}
	return values, keys
}

func ReadModelSettings(data []byte) (ModelSettings, error) {
	b, err := Member(data, ModelSettingsMember, 8<<20)
	if err != nil {
		return ModelSettings{}, err
	}
	d, err := ParseModelSettings(b)
	if err != nil {
		return d, err
	}
	archive, err := readArchive(data)
	var project map[string]json.RawMessage
	if err == nil {
		project, err = ReadProjectConfig(archive)
	}
	if err != nil {
		d.ResolutionState = "unavailable: " + err.Error()
	} else {
		d.SettingProvenance = ResolveModelSettings(d, project, nil, nil)
		d.ConfigurationWarnings = SupportConfigurationWarnings(d, project)
		d.ResolutionState = "recorded_project_object_part_inheritance; standard/process profile layers unavailable unless independently resolved; effective slicer values unknown"
	}
	return d, nil
}

func ParseModelSettings(data []byte) (ModelSettings, error) {
	d, err := parseModelSettings(data)
	if err != nil {
		return d, err
	}
	if len(d.Objects) == 0 {
		return d, errNoModelObjects
	}
	if issues := auditModelPlateMetadata(&d); len(issues) != 0 {
		return d, errors.New(strings.Join(issues, "; "))
	}
	return d, nil
}

func parseModelSettings(data []byte) (ModelSettings, error) {
	var d ModelSettings
	if err := decodeEvidenceXML(data, "config", &d); err != nil {
		return ModelSettings{}, err
	}
	seen := map[string]bool{}
	for i := range d.Objects {
		o := &d.Objects[i]
		if o.ID == "" || seen[o.ID] {
			return d, fmt.Errorf("%s /config/object[@id=%q]: missing or duplicate object ID", ModelSettingsMember, o.ID)
		}
		seen[o.ID] = true
		settings, duplicates := unambiguousMetadata(o.Metadata)
		if len(duplicates) != 0 {
			return d, fmt.Errorf("object %s: ambiguous duplicate metadata keys %v", o.ID, duplicates)
		}
		o.Settings = settings
		for j := range o.Parts {
			p := &o.Parts[j]
			settings, duplicates := unambiguousMetadata(p.Metadata)
			if len(duplicates) != 0 {
				return d, fmt.Errorf("object %s part %s: ambiguous duplicate metadata keys %v", o.ID, p.ID, duplicates)
			}
			p.Settings = settings
		}
	}
	return d, nil
}

func auditModelPlateMetadata(model *ModelSettings) []string {
	var issues []string
	for i := range model.Plates {
		plate := &model.Plates[i]
		settings, duplicates := unambiguousMetadata(plate.Metadata)
		plate.Settings = settings
		for _, key := range duplicates {
			issues = append(issues, fmt.Sprintf("%s plate record %d has ambiguous duplicate metadata key %q", ModelSettingsMember, i+1, key))
		}
		for j := range plate.Instances {
			instance := &plate.Instances[j]
			settings, duplicates := unambiguousMetadata(instance.Metadata)
			instance.Settings = settings
			for _, key := range duplicates {
				issues = append(issues, fmt.Sprintf("%s plate record %d instance record %d has ambiguous duplicate metadata key %q", ModelSettingsMember, i+1, j+1, key))
			}
		}
	}
	return issues
}

type ObjectDifference struct {
	Path     string `json:"path"`
	Original any    `json:"original"`
	Result   any    `json:"result"`
}
type ModelComparison struct {
	Matching           string                  `json:"matching"`
	Differences        []ObjectDifference      `json:"differences"`
	IgnoredMatrixNoise int                     `json:"ignored_matrix_noise"`
	OriginalObjects    int                     `json:"original_objects"`
	ResultObjects      int                     `json:"result_objects"`
	OriginalProvenance []ScopedSettingEvidence `json:"original_setting_provenance,omitempty"`
	ResultProvenance   []ScopedSettingEvidence `json:"result_setting_provenance,omitempty"`
}

func CompareModels(a, b ModelSettings) ModelComparison {
	out := ModelComparison{Matching: "object and part IDs; renumbered objects are reported as added/removed, not assumed identical", Differences: []ObjectDifference{}, OriginalObjects: len(a.Objects), ResultObjects: len(b.Objects), OriginalProvenance: a.SettingProvenance, ResultProvenance: b.SettingProvenance}
	flatten := func(d ModelSettings) map[string]any {
		m := map[string]any{}
		for _, o := range d.Objects {
			k := "object/" + o.ID
			m[k] = true
			for key, v := range o.Settings {
				m[k+"/settings/"+key] = v
			}
			partKeys := partOccurrenceKeys(o.Parts)
			for i, p := range o.Parts {
				q := k + "/part/" + partKeys[i]
				m[q] = true
				m[q+"/subtype"] = p.Subtype
				m[q+"/uuid"] = p.UUID
				for key, v := range p.Settings {
					m[q+"/settings/"+key] = v
				}
			}
		}
		for _, p := range d.Plates {
			k := "plate/" + p.Settings["plater_id"]
			for key, v := range p.Settings {
				if !strings.HasSuffix(key, "_file") {
					m[k+"/settings/"+key] = v
				}
			}
			for _, i := range p.Instances {
				q := k + "/instance/" + i.Settings["object_id"] + "/" + i.Settings["instance_id"]
				for key, v := range i.Settings {
					m[q+"/"+key] = v
				}
			}
		}
		return m
	}
	x, y := flatten(a), flatten(b)
	keys := map[string]bool{}
	for k := range x {
		keys[k] = true
	}
	for k := range y {
		keys[k] = true
	}
	sorted := make([]string, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)
	for _, k := range sorted {
		if !reflect.DeepEqual(x[k], y[k]) {
			if strings.HasSuffix(k, "/settings/matrix") && matrixNear(x[k], y[k]) {
				out.IgnoredMatrixNoise++
				continue
			}
			out.Differences = append(out.Differences, ObjectDifference{k, x[k], y[k]})
		}
	}
	return out
}

func matrixNear(a, b any) bool {
	x, ok := a.(string)
	if !ok {
		return false
	}
	y, ok := b.(string)
	if !ok {
		return false
	}
	p, q := strings.Fields(x), strings.Fields(y)
	if len(p) != 16 || len(q) != 16 {
		return false
	}
	for i := range p {
		u, e := strconv.ParseFloat(p[i], 64)
		v, f := strconv.ParseFloat(q[i], 64)
		if e != nil || f != nil || math.IsNaN(u) || math.IsNaN(v) || math.IsInf(u, 0) || math.IsInf(v, 0) || math.Abs(u-v) > 1e-6 {
			return false
		}
	}
	return true
}

func partOccurrenceKeys(parts []ModelPart) []string {
	counts := make(map[string]int)
	for _, part := range parts {
		counts[part.ID]++
	}
	seen := make(map[string]int)
	keys := make([]string, len(parts))
	for i, part := range parts {
		keys[i] = part.ID
		if part.ID == "" || counts[part.ID] > 1 {
			seen[part.ID]++
			keys[i] += fmt.Sprintf("/occurrence/%d", seen[part.ID])
		}
	}
	return keys
}
