package analysis

import (
	"bytes"
	"encoding/xml"
	"io"
	"net/url"
	"path"
	"regexp"
	"strings"
)

var bambuPlatePreview = regexp.MustCompile(`(?i)^metadata/(plate_(no_light_)?[0-9]+(_small)?|top_[0-9]+|pick_[0-9]+|bbl_thumbnail)\.png$|^metadata/plate_[0-9]+\.json$`)

func (p *ProjectArchive) replaceLayout(replacements map[string][]byte) ([]byte, error) {
	return p.replaceLayoutRemoving(replacements, nil, nil)
}

// PackageReference records one removed metadata element, relationship or
// content-type override.
type PackageReference struct {
	Member string `json:"member"`
	Kind   string `json:"kind"`
	Key    string `json:"key,omitempty"`
	Value  string `json:"value"`
}

// rewritePackage removes members together with plate metadata entries chosen
// by dropPlate and every package relationship or content-type override that
// targets a removed member. dropPlate receives the metadata key and the
// cleaned package path of its value; it may add further members to remove.
func (p *ProjectArchive) rewritePackage(replacements map[string][]byte, remove map[string]bool, dropPlate func(key, target string) bool, log *[]PackageReference, allowSliced bool) ([]byte, error) {
	record := func(member, kind, key, value string) {
		if log != nil {
			*log = append(*log, PackageReference{Member: member, Kind: kind, Key: key, Value: value})
		}
	}
	model := replacements[ModelSettingsMember]
	if model == nil && p.members[ModelSettingsMember] != nil {
		var err error
		model, err = p.Read(ModelSettingsMember)
		if err != nil {
			return nil, err
		}
	}
	if model != nil {
		metadata, changed, err := filterLayoutXML(model, func(stack []xml.Name, elem xml.StartElement) bool {
			if len(stack) != 2 || stack[0] != (xml.Name{Local: "config"}) || stack[1] != (xml.Name{Local: "plate"}) ||
				elem.Name != (xml.Name{Local: "metadata"}) {
				return false
			}
			key, value := attribute(elem, "key"), attribute(elem, "value")
			if !dropPlate(key, path.Clean(strings.TrimPrefix(value, "/"))) {
				return false
			}
			record(ModelSettingsMember, "plate_metadata", key, value)
			return true
		})
		if err != nil {
			return nil, err
		}
		if changed {
			replacements[ModelSettingsMember] = metadata
		}
	}
	for name := range p.members {
		isRels := strings.HasSuffix(name, ".rels") && path.Base(path.Dir(name)) == "_rels"
		if !isRels && name != "[Content_Types].xml" {
			continue
		}
		raw, err := p.Read(name)
		if err != nil {
			return nil, err
		}
		metadata, changed, err := filterLayoutXML(raw, func(stack []xml.Name, elem xml.StartElement) bool {
			if len(stack) != 1 {
				return false
			}
			if isRels && stack[0].Local == "Relationships" && elem.Name.Local == "Relationship" &&
				attribute(elem, "TargetMode") != "External" {
				u, err := url.Parse(attribute(elem, "Target"))
				if err != nil || u.IsAbs() || u.Host != "" {
					return false
				}
				target := strings.TrimPrefix(u.Path, "/")
				if !strings.HasPrefix(u.Path, "/") {
					target = path.Join(path.Dir(path.Dir(name)), target)
				}
				if remove[path.Clean(target)] {
					record(name, "relationship", attribute(elem, "Type"), attribute(elem, "Target"))
					return true
				}
				return false
			}
			if isRels || stack[0].Local != "Types" || elem.Name.Local != "Override" {
				return false
			}
			u, err := url.Parse(attribute(elem, "PartName"))
			if err == nil && !u.IsAbs() && u.Host == "" && strings.HasPrefix(u.Path, "/") &&
				remove[strings.TrimPrefix(path.Clean(u.Path), "/")] {
				record(name, "content_type_override", attribute(elem, "ContentType"), attribute(elem, "PartName"))
				return true
			}
			return false
		})
		if err != nil {
			return nil, err
		}
		if changed {
			replacements[name] = metadata
		}
	}
	return p.writeMembers(replacements, remove, allowSliced)
}

func previewMetadataKey(key string) bool {
	switch key {
	case "thumbnail_file", "thumbnail_no_light_file", "top_file", "pick_file", "pattern_bbox_file":
		return true
	default:
		return false
	}
}

func filterLayoutXML(raw []byte, drop func([]xml.Name, xml.StartElement) bool) ([]byte, bool, error) {
	d := xml.NewDecoder(bytes.NewReader(raw))
	var stack []xml.Name
	var out bytes.Buffer
	kept, start, depth := 0, 0, -1
	for {
		offset := int(d.InputOffset())
		token, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, false, err
		}
		switch elem := token.(type) {
		case xml.StartElement:
			if depth < 0 && drop(stack, elem) {
				depth, start = len(stack), offset
			}
			stack = append(stack, elem.Name)
		case xml.EndElement:
			stack = stack[:len(stack)-1]
			if depth == len(stack) {
				out.Write(raw[kept:start])
				kept, depth = int(d.InputOffset()), -1
			}
		}
	}
	if kept == 0 {
		return raw, false, nil
	}
	out.Write(raw[kept:])
	return out.Bytes(), true, nil
}
