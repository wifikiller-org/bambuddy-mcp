package analysis

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
)

type Metadata struct {
	Key   string `xml:"key,attr"`
	Value string `xml:"value,attr"`
}
type Warning struct {
	Message string `xml:"msg,attr" json:"message"`
	Level   int    `xml:"level,attr" json:"level"`
	Code    string `xml:"error_code,attr" json:"code"`
}
type Filament struct {
	ID         int      `xml:"id,attr" json:"id"`
	Type       string   `xml:"type,attr" json:"type"`
	Color      string   `xml:"color,attr" json:"color"`
	Grams      float64  `xml:"-" json:"grams"`
	Meters     float64  `xml:"-" json:"meters"`
	UsedGrams  *float64 `xml:"used_g,attr" json:"recorded_grams"`
	UsedMeters *float64 `xml:"used_m,attr" json:"recorded_meters"`
}
type Plate struct {
	Index             int        `json:"index"`
	Seconds           int64      `json:"seconds"`
	Grams             float64    `json:"grams"`
	RecordedGrams     *float64   `json:"recorded_grams"`
	FirstLayerSeconds *float64   `json:"first_layer_seconds"`
	Support           string     `json:"support_used"`
	Outside           string     `json:"outside"`
	Warnings          []Warning  `json:"warnings"`
	Filaments         []Filament `json:"filaments"`
}
type Report struct {
	Version      string                         `json:"slicer_version"`
	Plates       []Plate                        `json:"plates"`
	Seconds      int64                          `json:"total_seconds"`
	Grams        float64                        `json:"total_grams"`
	Usage        FilamentUsage                  `json:"filament_usage"`
	PathEvidence map[string]LayerEvidence       `json:"path_evidence,omitempty"`
	SupportPaths map[string]SupportPathEvidence `json:"support_path_validation,omitempty"`
}

type LayerEvidence struct {
	State   string       `json:"state"`
	Error   string       `json:"error,omitempty"`
	Summary *LayerReport `json:"summary,omitempty"`
}

func (r *Report) AddLayerEvidence(ctx context.Context, data []byte) {
	r.PathEvidence = map[string]LayerEvidence{}
	r.SupportPaths = map[string]SupportPathEvidence{}
	model, modelErr := ReadModelSettings(data)
	archive, configErr := OpenProjectArchive(data)
	var project map[string]json.RawMessage
	if configErr == nil {
		project, configErr = ReadProjectConfig(archive)
	}
	for _, plate := range r.Plates {
		err := ctx.Err()
		var gcode []byte
		if err == nil {
			gcode, err = PlateGcode(data, plate.Index)
		}
		var layers LayerReport
		if err == nil {
			layers, _, err = ParseLayers(ctx, gcode, 0)
		}
		evidence := LayerEvidence{State: "unavailable"}
		if err != nil {
			evidence.Error = err.Error()
		} else {
			layers.Layers = nil
			evidence.State, evidence.Summary = "available", &layers
		}
		r.PathEvidence[strconv.Itoa(plate.Index)] = evidence
		if err == nil && modelErr == nil && configErr == nil {
			r.SupportPaths[strconv.Itoa(plate.Index)] = supportPathChecks(gcode, model, project, layers)
		} else {
			r.SupportPaths[strconv.Itoa(plate.Index)] = SupportPathEvidence{State: "unknown", Unknown: []string{fmt.Sprintf("path/configuration evidence unavailable: paths=%v model=%v project=%v", err, modelErr, configErr)}}
		}
	}
}

func Member(data []byte, name string, limit int64) ([]byte, error) {
	z, e := readArchive(data)
	if e != nil {
		return nil, e
	}
	for _, f := range z.zip.File {
		if f.Name == name {
			if f.UncompressedSize64 > uint64(limit) {
				return nil, fmt.Errorf("ZIP member %s exceeds operation limit of %d bytes", name, limit)
			}
			r, e := f.Open()
			if e != nil {
				return nil, e
			}
			defer r.Close()
			b, e := io.ReadAll(io.LimitReader(r, limit+1))
			if int64(len(b)) > limit {
				return nil, fmt.Errorf("ZIP member %s exceeds operation limit of %d bytes", name, limit)
			}
			return b, e
		}
	}
	return nil, fmt.Errorf("missing archive member: %s", name)
}

func Parse(data []byte) (Report, error) {
	var out Report
	b, e := Member(data, "Metadata/slice_info.config", 8<<20)
	if e != nil {
		return out, e
	}
	var doc struct {
		Header []Metadata `xml:"header>header_item"`
		Plates []struct {
			Metadata  []Metadata `xml:"metadata"`
			Warnings  []Warning  `xml:"warning"`
			Filaments []Filament `xml:"filament"`
		} `xml:"plate"`
	}
	if e = decodeEvidenceXML(b, "config", &doc); e != nil {
		return out, e
	}
	for _, m := range doc.Header {
		if m.Key == "X-BBL-Client-Version" {
			out.Version = m.Value
		}
	}
	seen := map[int]bool{}
	for _, p := range doc.Plates {
		m, duplicates := unambiguousMetadata(p.Metadata)
		if len(duplicates) != 0 {
			return out, fmt.Errorf("duplicate slice_info plate metadata keys: %v", duplicates)
		}
		idx, e := strconv.Atoi(m["index"])
		if e != nil || idx < 1 || seen[idx] {
			return out, fmt.Errorf("invalid plate index")
		}
		seen[idx] = true
		sec, e := strconv.ParseInt(m["prediction"], 10, 64)
		if e != nil || sec < 0 || sec > 31536000 {
			return out, fmt.Errorf("invalid prediction for plate %d", idx)
		}
		var weight *float64
		if raw, ok := m["weight"]; ok && raw != "" {
			g, e := strconv.ParseFloat(raw, 64)
			if e != nil || !nonnegative(g) {
				return out, fmt.Errorf("invalid weight for plate %d", idx)
			}
			weight = &g
		}
		for i := range p.Filaments {
			f := &p.Filaments[i]
			if f.UsedGrams != nil && nonnegative(*f.UsedGrams) {
				f.Grams = *f.UsedGrams
			} else {
				f.UsedGrams = nil
			}
			if f.UsedMeters != nil && nonnegative(*f.UsedMeters) {
				f.Meters = *f.UsedMeters
			} else {
				f.UsedMeters = nil
			}
		}
		plate := Plate{Index: idx, Seconds: sec, RecordedGrams: weight, Support: m["support_used"], Outside: m["outside"], Warnings: p.Warnings, Filaments: p.Filaments}
		if v, e := strconv.ParseFloat(m["first_layer_time"], 64); e == nil && v >= 1 && v <= float64(sec) {
			plate.FirstLayerSeconds = &v
		}
		usage := (Report{Plates: []Plate{plate}}).filamentUsage()
		if usage.Grams != nil {
			plate.Grams = *usage.Grams
		}
		out.Plates = append(out.Plates, plate)
		out.Seconds += sec
	}
	if len(out.Plates) == 0 {
		return out, fmt.Errorf("no sliced plates")
	}
	out.Usage = out.filamentUsage()
	if out.Usage.Grams != nil {
		out.Grams = *out.Usage.Grams
	}
	return out, nil
}
