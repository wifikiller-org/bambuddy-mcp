package analysis

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

const (
	GCodeByteIdentical = "byte_identical"
	GCodeSemantic      = "semantically_equivalent"
	GCodeDeviating     = "deviating"
	GCodeUnverifiable  = "not_fully_verifiable"
)

// GCodeNormalizationRules documents what is ignored before the semantic comparison.
var GCodeNormalizationRules = []string{
	"Line endings and trailing whitespace are normalised.",
	"Free-text comments (header, estimates, timestamps, slicer version and every config block line) are dropped.",
	"Upper-case structural markers (for example CHANGE_LAYER, Z_HEIGHT:, FEATURE:, TYPE:) and every executable command are kept verbatim.",
	"Inline comments after a command are dropped.",
	"Slicer version, generation time and other non-print metadata never count as a deviation.",
}

type GCodeCheck struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Historical string `json:"historical,omitempty"`
	Candidate  string `json:"candidate,omitempty"`
	Note       string `json:"note,omitempty"`
}

type GCodeComparison struct {
	Classification string       `json:"classification"`
	Checks         []GCodeCheck `json:"checks"`
	Deviations     []string     `json:"deviations"`
	Limitations    []string     `json:"limitations"`
	Normalization  []string     `json:"normalization_rules"`
}

// structuralMarker reports upper-case marker comments such as "; FEATURE: x" or ";TYPE:x".
func structuralMarker(text string) bool {
	token := strings.TrimLeft(strings.TrimPrefix(text, ";"), " ")
	if i := strings.IndexAny(token, ": "); i >= 0 {
		token = token[:i]
	}
	if len(token) < 3 {
		return false
	}
	for _, r := range token {
		if (r < 'A' || r > 'Z') && r != '_' && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

func normaliseGCode(data []byte) []byte {
	var out bytes.Buffer
	for line := range bytes.SplitSeq(data, []byte{'\n'}) {
		text := strings.TrimSpace(string(line))
		if text == "" {
			continue
		}
		if strings.HasPrefix(text, ";") {
			if !structuralMarker(text) {
				continue
			}
		} else if i := strings.Index(text, ";"); i >= 0 {
			text = strings.TrimSpace(text[:i])
		}
		out.WriteString(text)
		out.WriteByte('\n')
	}
	return out.Bytes()
}

// configKeysNotCompared are volatile or purely informational G-code config keys.
var configKeysNotCompared = map[string]bool{"version": true, "bambu_version": true, "filename_format": true, "post_process": true}

func headerNumber(gcode []byte, key string) (float64, bool) {
	for line := range bytes.SplitSeq(gcode, []byte{'\n'}) {
		text := strings.TrimSpace(string(line))
		if !strings.HasPrefix(text, "; "+key) {
			continue
		}
		_, value, ok := strings.Cut(text, "=")
		if !ok {
			_, value, ok = strings.Cut(text, ":")
		}
		if v, err := strconv.ParseFloat(strings.TrimSpace(value), 64); ok && err == nil {
			return v, true
		}
	}
	return 0, false
}

func relativeDifference(a, b float64) float64 {
	return math.Abs(a-b) / math.Max(math.Max(math.Abs(a), math.Abs(b)), 1e-9)
}

// CompareGCode compares a historical and a candidate G-code. Similar time or
// consumption is only reported and never used to claim identical toolpaths.
func CompareGCode(ctx context.Context, historical, candidate []byte) GCodeComparison {
	out := GCodeComparison{Checks: []GCodeCheck{}, Deviations: []string{}, Normalization: GCodeNormalizationRules,
		Limitations: []string{"Estimated time and filament consumption are reported for information only; similar values do not prove identical toolpaths."}}
	deviate := func(name, h, c, note string) {
		out.Checks = append(out.Checks, GCodeCheck{name, "deviating", h, c, note})
		out.Deviations = append(out.Deviations, name)
	}
	ok := func(name, h, c, note string) {
		out.Checks = append(out.Checks, GCodeCheck{name, "match", h, c, note})
	}
	if bytes.Equal(historical, candidate) {
		out.Classification = GCodeByteIdentical
		ok("bytes", "", "", "identical")
		return out
	}
	hc, cc := GCodeConfigBlock(historical), GCodeConfigBlock(candidate)
	verifiable := len(hc) > 0 && len(cc) > 0
	if !verifiable {
		out.Limitations = append(out.Limitations, "a CONFIG_BLOCK is missing in one G-code; settings cannot be compared")
	}
	var keys []string
	for k := range hc {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	diffs, missing, extra := 0, 0, 0
	for k := range cc {
		if _, present := hc[k]; !present && !configKeysNotCompared[k] {
			extra++
		}
	}
	for _, k := range keys {
		if configKeysNotCompared[k] {
			continue
		}
		v, present := cc[k]
		switch {
		case !present:
			missing++
		case !SameProcessConfigValue(k, hc[k], v):
			diffs++
			deviate("setting:"+k, hc[k], v, "")
		}
	}
	if verifiable {
		ok("settings", fmt.Sprint(len(keys)), fmt.Sprint(len(keys)-diffs-missing), fmt.Sprintf("%d compared equal, %d differ, %d absent in candidate, %d only in candidate", len(keys)-diffs-missing, diffs, missing, extra))
		if missing+extra > 0 {
			verifiable = false
			out.Limitations = append(out.Limitations, fmt.Sprintf("settings evidence is incomplete (%d absent in candidate, %d only in candidate)", missing, extra))
		}
	}
	hr, _, herr := ParseLayers(ctx, historical, 0)
	cr, _, cerr := ParseLayers(ctx, candidate, 0)
	parsed := herr == nil && cerr == nil
	if !parsed {
		out.Limitations = append(out.Limitations, fmt.Sprintf("toolpath statistics unavailable (%v / %v)", herr, cerr))
	} else {
		compare := func(name string, a, b float64) {
			if math.Abs(a-b) <= 0.01 || relativeDifference(a, b) <= 1e-4 {
				ok(name, fmt.Sprintf("%.3f", a), fmt.Sprintf("%.3f", b), "")
			} else {
				deviate(name, fmt.Sprintf("%.3f", a), fmt.Sprintf("%.3f", b), "")
			}
		}
		if len(hr.Layers) != len(cr.Layers) {
			deviate("layer_count", fmt.Sprint(len(hr.Layers)), fmt.Sprint(len(cr.Layers)), "")
		} else {
			ok("layer_count", fmt.Sprint(len(hr.Layers)), fmt.Sprint(len(cr.Layers)), "")
			for i := range hr.Layers {
				if math.Abs(hr.Layers[i].Z-cr.Layers[i].Z) > 1e-3 {
					deviate("layer_z", fmt.Sprintf("layer %d %.3f", i+1, hr.Layers[i].Z), fmt.Sprintf("%.3f", cr.Layers[i].Z), "")
					break
				}
			}
			per := map[string]func(LayerStat) float64{"model": func(l LayerStat) float64 { return l.ModelMM }, "support": func(l LayerStat) float64 { return l.SupportMM },
				"support_interface": func(l LayerStat) float64 { return l.SupportInterfaceMM }, "brim": func(l LayerStat) float64 { return l.BrimMM },
				"raft_base": func(l LayerStat) float64 { return l.RaftBaseMM }, "raft_interface": func(l LayerStat) float64 { return l.RaftInterfaceMM }}
			names := make([]string, 0, len(per))
			for n := range per {
				names = append(names, n)
			}
			sort.Strings(names)
			for _, n := range names {
				var a, b float64
				bad := -1
				for i := range hr.Layers {
					x, y := per[n](hr.Layers[i]), per[n](cr.Layers[i])
					a, b = a+x, b+y
					if bad < 0 && math.Abs(x-y) > 0.01 && relativeDifference(x, y) > 1e-4 {
						bad = i + 1
					}
				}
				compare("path_mm:"+n, a, b)
				if bad > 0 {
					deviate("path_mm_per_layer:"+n, "", "", fmt.Sprintf("first differing layer %d", bad))
				}
			}
			for i := range hr.Layers {
				if hr.Layers[i].ExtrusionMoves != cr.Layers[i].ExtrusionMoves {
					deviate("extrusion_moves", fmt.Sprintf("layer %d: %d", i+1, hr.Layers[i].ExtrusionMoves), fmt.Sprint(cr.Layers[i].ExtrusionMoves), "")
					break
				}
			}
		}
	}
	for _, h := range []struct{ key, name string }{{"total filament weight [g]", "filament_weight_g"}, {"total filament used [g]", "filament_weight_g"}, {"total estimated time", "estimated_time"}} {
		a, aok := headerNumber(historical, h.key)
		b, bok := headerNumber(candidate, h.key)
		if aok && bok {
			note := "information only"
			if relativeDifference(a, b) > 0.02 {
				note = "differs by more than 2 %; information only"
			}
			out.Checks = append(out.Checks, GCodeCheck{h.name, "informational", fmt.Sprint(a), fmt.Sprint(b), note})
		}
	}
	switch {
	case len(out.Deviations) > 0:
		out.Classification = GCodeDeviating
	case verifiable && parsed && bytes.Equal(normaliseGCode(historical), normaliseGCode(candidate)):
		out.Classification = GCodeSemantic
		ok("normalised_commands", "", "", "executable commands and structural markers identical after normalisation")
	default:
		out.Classification = GCodeUnverifiable
		out.Limitations = append(out.Limitations, "settings evidence is incomplete or executable commands differ; identical toolpaths are not proven")
	}
	return out
}
