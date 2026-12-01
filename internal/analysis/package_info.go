package analysis

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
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
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	out := make([]PackageMember, 0, len(r.File))
	for _, f := range r.File {
		out = append(out, PackageMember{f.Name, f.UncompressedSize64})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func Paint(data []byte) ([]PaintSummary, error) {
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	out := []PaintSummary{}
	var total uint64
	for _, f := range r.File {
		if !strings.HasSuffix(strings.ToLower(f.Name), ".model") {
			continue
		}
		total += f.UncompressedSize64
		if f.UncompressedSize64 > 64<<20 || total > 128<<20 {
			return nil, errModelLimit
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		raw, err := io.ReadAll(io.LimitReader(rc, 64<<20+1))
		rc.Close()
		if err != nil {
			return nil, err
		}
		s := PaintSummary{Member: f.Name, Supports: bytes.Count(raw, []byte(` paint_supports="`)), Seam: bytes.Count(raw, []byte(` paint_seam="`)),
			Color: bytes.Count(raw, []byte(` paint_color="`)), FuzzySkin: bytes.Count(raw, []byte(` paint_fuzzy_skin="`))}
		if s.Supports+s.Seam+s.Color+s.FuzzySkin > 0 {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Member < out[j].Member })
	return out, nil
}

var errModelLimit = errString("model size limit exceeded")

type errString string

func (e errString) Error() string { return string(e) }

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
	if err = xml.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	out := map[int][]SlicedObject{}
	for _, plate := range doc.Plates {
		index, err := strconv.Atoi(metadataMap(plate.Metadata)["index"])
		if err == nil && len(plate.Objects) > 0 {
			out[index] = plate.Objects
		}
	}
	return out, nil
}
