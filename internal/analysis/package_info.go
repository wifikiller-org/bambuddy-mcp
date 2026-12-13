package analysis

import (
	"encoding/xml"
	"fmt"
	"io"
	"sort"
	"strconv"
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
	root, err := mergeXML(raw, 3, func(_ []*mergeElement, e xml.StartElement, _, _ int) error {
		return validateUniqueXMLAttributes(e)
	})
	if err != nil {
		return nil, err
	}
	if root.Name.Local != "config" {
		return nil, fmt.Errorf("invalid slice_info root <%s>", root.Name.Local)
	}
	out := map[int][]SlicedObject{}
	seenPlates := map[int]bool{}
	for _, plate := range root.children {
		if plate.Name != (xml.Name{Space: root.Name.Space, Local: "plate"}) {
			continue
		}
		var indexValue string
		var hasIndex bool
		var objects []SlicedObject
		for _, child := range plate.children {
			if child.Name.Space != root.Name.Space {
				continue
			}
			switch child.Name.Local {
			case "metadata":
				if child.attr("key") != "index" {
					continue
				}
				if hasIndex {
					return nil, fmt.Errorf("duplicate slice_info plate index metadata")
				}
				indexValue, hasIndex = child.attr("value"), true
			case "object":
				id := child.attr("identify_id")
				if _, err := parseCanonicalInt(id, 1); err != nil {
					return nil, fmt.Errorf("invalid slice_info identify_id %q", id)
				}
				var skipped bool
				if value := child.attr("skipped"); value != "" {
					parsed, err := strconv.ParseBool(strings.TrimSpace(value))
					if err != nil {
						return nil, fmt.Errorf("slice_info object %s has invalid skipped value %q", id, value)
					}
					skipped = parsed
				}
				objects = append(objects, SlicedObject{IdentifyID: id, Name: child.attr("name"), Skipped: skipped})
			}
		}
		index, err := parseCanonicalInt(indexValue, 1)
		if err != nil {
			if len(objects) != 0 {
				return nil, fmt.Errorf("invalid slice_info plate index %q on a plate with object labels", indexValue)
			}
			continue
		}
		if seenPlates[index] {
			return nil, fmt.Errorf("duplicate slice_info plate index %d", index)
		}
		seenPlates[index] = true
		if len(objects) > 0 {
			out[index] = objects
		}
	}
	return out, nil
}
