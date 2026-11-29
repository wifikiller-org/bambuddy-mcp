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
	remove := map[string]bool{}
	for name := range p.members {
		if bambuPlatePreview.MatchString(name) {
			remove[name] = true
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
				elem.Name != (xml.Name{Local: "metadata"}) || !previewMetadataKey(attribute(elem, "key")) {
				return false
			}
			name := path.Clean(strings.TrimPrefix(attribute(elem, "value"), "/"))
			if p.members[name] != nil && strings.HasPrefix(name, "Metadata/") && (strings.EqualFold(path.Ext(name), ".png") || bambuPlatePreview.MatchString(name)) {
				remove[name] = true
			}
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
				return remove[path.Clean(target)]
			}
			if isRels || stack[0].Local != "Types" || elem.Name.Local != "Override" {
				return false
			}
			u, err := url.Parse(attribute(elem, "PartName"))
			return err == nil && !u.IsAbs() && u.Host == "" && strings.HasPrefix(u.Path, "/") &&
				remove[strings.TrimPrefix(path.Clean(u.Path), "/")]
		})
		if err != nil {
			return nil, err
		}
		if changed {
			replacements[name] = metadata
		}
	}
	return p.replaceMembers(replacements, remove)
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
