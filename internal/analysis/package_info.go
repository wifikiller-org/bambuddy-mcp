package analysis

import (
	"encoding/xml"
	"fmt"
	"io"
	"sort"
	"strings"
)

type PackageMember struct {
	Name string `json:"name"`
	Size uint64 `json:"uncompressed_bytes"`
}

// PaintSummary counts painted triangle attributes per model member. Bambu
// stores support enforcers/blockers, seams and colour painting this way.
type PaintSummary struct {
	Member    string `json:"member"`
	Supports  int    `json:"paint_supports_triangles"`
	Seam      int    `json:"paint_seam_triangles"`
	Color     int    `json:"paint_color_triangles"`
	FuzzySkin int    `json:"paint_fuzzy_skin_triangles"`
}

// PackageMembers lists ZIP members without decompressing them.
func PackageMembers(data []byte) ([]PackageMember, error) {
	r, err := readArchive(data)
	if err != nil {
		return nil, err
	}
	out := make([]PackageMember, 0, len(r.zip.File))
	for _, f := range r.zip.File {
		out = append(out, PackageMember{f.Name, f.UncompressedSize64})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func Paint(data []byte) ([]PaintSummary, error) {
	r, err := readArchive(data)
	if err != nil {
		return nil, err
	}
	out := []PaintSummary{}
	var total uint64
	for _, f := range r.zip.File {
		if !strings.HasSuffix(strings.ToLower(f.Name), ".model") {
			continue
		}
		if err := checkModelSize(f, &total); err != nil {
			return nil, err
		}
		s := PaintSummary{Member: f.Name}
		err := scanModel(f, func(d *xml.Decoder) error {
			for {
				token, err := d.Token()
				if err == io.EOF {
					return nil
				}
				if err != nil {
					return err
				}
				if _, directive := token.(xml.Directive); directive {
					return fmt.Errorf("XML directives are unsupported")
				}
				if start, ok := token.(xml.StartElement); ok && start.Name.Local == "triangle" {
					for _, a := range start.Attr {
						switch a.Name.Local {
						case "paint_supports":
							s.Supports++
						case "paint_seam":
							s.Seam++
						case "paint_color":
							s.Color++
						case "paint_fuzzy_skin":
							s.FuzzySkin++
						}
					}
				}
			}
		})
		if err != nil {
			return nil, err
		}
		if s.Supports+s.Seam+s.Color+s.FuzzySkin > 0 {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Member < out[j].Member })
	return out, nil
}

// SlicedObjectLabels reads per-plate object labels from slice_info.config.
func SlicedObjectLabels(data []byte) (map[int][]SlicedObject, error) {
	raw, err := Member(data, "Metadata/slice_info.config", 8<<20)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Plates []struct {
			Metadata []Metadata     `xml:"metadata"`
			Objects  []SlicedObject `xml:"object"`
		} `xml:"plate"`
	}
	if err := decodeEvidenceXML(raw, "config", &doc); err != nil {
		return nil, err
	}
	out := map[int][]SlicedObject{}
	seenPlates := map[int]bool{}
	for _, plate := range doc.Plates {
		settings, duplicates := unambiguousMetadata(plate.Metadata)
		for _, key := range duplicates {
			if key == "index" {
				return nil, fmt.Errorf("duplicate slice_info plate index metadata")
			}
		}
		indexValue := settings["index"]
		index, err := parseCanonicalInt(indexValue, 1)
		if err != nil {
			if len(plate.Objects) != 0 {
				return nil, fmt.Errorf("invalid slice_info plate index %q on a plate with object labels", indexValue)
			}
			continue
		}
		if seenPlates[index] {
			return nil, fmt.Errorf("duplicate slice_info plate index %d", index)
		}
		seenPlates[index] = true
		for _, object := range plate.Objects {
			if _, err := parseCanonicalInt(object.IdentifyID, 1); err != nil {
				return nil, fmt.Errorf("invalid slice_info identify_id %q", object.IdentifyID)
			}
		}
		if len(plate.Objects) > 0 {
			out[index] = plate.Objects
		}
	}
	return out, nil
}
