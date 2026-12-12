package analysis

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
)

const (
	contentTypesMember = "[Content_Types].xml"
	rootRelsMember     = "_rels/.rels"
	modelRelsMember    = "3D/_rels/3dmodel.model.rels"
	configRelsMember   = "Metadata/_rels/model_settings.config.rels"
	modelRelation      = "http://schemas.microsoft.com/3dmanufacturing/2013/01/3dmodel"
	relationshipNS     = "http://schemas.openxmlformats.org/package/2006/relationships"
	contentTypeNS      = "http://schemas.openxmlformats.org/package/2006/content-types"
)

var embedded3MFPreset = regexp.MustCompile(`^Metadata/(print_setting|process_settings|filament_settings|machine_settings)_[1-9][0-9]*\.config$`)

func sortedStrings[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func sortedArchiveMembers(p *ProjectArchive) []string { return sortedStrings(p.members) }

type mergePackage struct {
	members   map[string][]byte
	defaults  map[string]string
	overrides map[string]string
}

func (pkg *mergePackage) add(name string, data []byte) error {
	if _, exists := pkg.members[name]; exists {
		return fmt.Errorf("result member collision: %s", name)
	}
	pkg.members[name] = data
	return nil
}

func mergePartTarget(member, target string) (string, error) {
	u, err := url.Parse(target)
	if err != nil || u.IsAbs() || u.Host != "" || u.RawQuery != "" || u.Fragment != "" || u.Path == "" {
		return "", fmt.Errorf("unsupported package target %q", target)
	}
	name := strings.TrimPrefix(u.Path, "/")
	if !strings.HasPrefix(u.Path, "/") {
		name = path.Join(path.Dir(path.Dir(member)), name)
	}
	if path.Clean(name) != name || name == ".." || strings.HasPrefix(name, "../") {
		return "", fmt.Errorf("invalid package target %q", target)
	}
	return name, nil
}

func (pkg *mergePackage) mergeTypes(p *ProjectArchive, n *mergeModelNamespace) error {
	raw, err := p.Read(contentTypesMember)
	if err != nil {
		return err
	}
	root, err := mergeXML(raw, 2, nil)
	if err != nil || root.Name != (xml.Name{Space: contentTypeNS, Local: "Types"}) {
		return fmt.Errorf("invalid content types: %v", err)
	}
	for _, e := range root.children {
		kind := e.attr("ContentType")
		if e.Name.Space != contentTypeNS || kind == "" || len(e.Attr) != 2 {
			return fmt.Errorf("unsupported content type element %s", e.Name.Local)
		}
		switch e.Name.Local {
		case "Default":
			ext := e.attr("Extension")
			if ext == "" {
				return fmt.Errorf("content type without an extension")
			}
			if old := pkg.defaults[ext]; old != "" && old != kind {
				return fmt.Errorf("incompatible content types for .%s", ext)
			}
			pkg.defaults[ext] = kind
		case "Override":
			name, err := mergePartTarget(contentTypesMember, e.attr("PartName"))
			if err != nil {
				return err
			}
			if slices.Contains(positionalObjectFiles, name) || name == filamentSequenceMember || embedded3MFPreset.MatchString(name) || name == ModelSettingsMember || name == ProjectSettingsMember {
				// These members either retain their names or are omitted if unselected.
			} else if to := n.paths[name]; to != "" {
				name = to
			} else if bambuPlatePreview.MatchString(name) || n.models[name] != nil {
				continue
			} else {
				return fmt.Errorf("unknown content type override for %s", name)
			}
			if old := pkg.overrides[name]; old != "" && old != kind {
				return fmt.Errorf("incompatible content types for %s", name)
			}
			pkg.overrides[name] = kind
		default:
			return fmt.Errorf("unknown content type element %s", e.Name.Local)
		}
	}
	return nil
}

func verifyMergeRelations(p *ProjectArchive, member string, out *MergeSourcePlan) error {
	raw, err := p.Read(member)
	if err != nil {
		return err
	}
	root, err := mergeXML(raw, 2, nil)
	if err != nil || root.Name != (xml.Name{Space: relationshipNS, Local: "Relationships"}) {
		return fmt.Errorf("%s has invalid relationship XML: %v", member, err)
	}
	seen := map[string]bool{}
	hasRoot := false
	for _, e := range root.children {
		kind, id := e.attr("Type"), e.attr("Id")
		name, err := mergePartTarget(member, e.attr("Target"))
		if err != nil || e.Name != (xml.Name{Space: relationshipNS, Local: "Relationship"}) || id == "" || seen[id] || len(e.Attr) != 3 {
			return fmt.Errorf("%s contains invalid or unsupported relationship: %v", member, err)
		}
		seen[id] = true
		switch {
		case member == rootRelsMember && kind == modelRelation && name == mergeRoot && !hasRoot:
			hasRoot = true
		case member == modelRelsMember && kind == modelRelation && strings.HasPrefix(name, "3D/Objects/") &&
			strings.HasSuffix(name, ".model") && p.members[name] != nil:
		case member == rootRelsMember && bambuPlatePreview.MatchString(name) &&
			(strings.HasPrefix(kind, relationshipNS) || strings.HasPrefix(kind, "http://schemas.bambulab.com/package/2021/")):
			out.RemovedReferences = append(out.RemovedReferences, PackageReference{member, "relationship", kind, name})
		default:
			return fmt.Errorf("%s has unsupported relationship %q to %s", member, kind, name)
		}
	}
	if member == rootRelsMember && !hasRoot {
		return fmt.Errorf("root model relationship missing")
	}
	return nil
}

func xmlAttributeText(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s)) // bytes.Buffer does not return write errors
	return b.String()
}

func (pkg *mergePackage) zip() ([]byte, error) {
	var types bytes.Buffer
	fmt.Fprintf(&types, `<Types xmlns="%s">`, contentTypeNS)
	for _, ext := range sortedStrings(pkg.defaults) {
		fmt.Fprintf(&types, `<Default Extension="%s" ContentType="%s"/>`, xmlAttributeText(ext), xmlAttributeText(pkg.defaults[ext]))
	}
	for _, name := range sortedStrings(pkg.overrides) {
		if _, exists := pkg.members[name]; exists {
			fmt.Fprintf(&types, `<Override PartName="/%s" ContentType="%s"/>`, xmlAttributeText(name), xmlAttributeText(pkg.overrides[name]))
		}
	}
	types.WriteString("</Types>")
	pkg.members[contentTypesMember] = types.Bytes()

	relations := func(targets []string) []byte {
		var b bytes.Buffer
		fmt.Fprintf(&b, `<Relationships xmlns="%s">`, relationshipNS)
		for i, target := range targets {
			encoded := (&url.URL{Path: "/" + target}).EscapedPath()
			fmt.Fprintf(&b, `<Relationship Target="%s" Id="rel-%d" Type="%s"/>`, xmlAttributeText(encoded), i+1, modelRelation)
		}
		b.WriteString("</Relationships>")
		return b.Bytes()
	}
	pkg.members[rootRelsMember] = relations([]string{mergeRoot})
	names := sortedStrings(pkg.members)
	var models []string
	for _, name := range names {
		if strings.HasPrefix(name, "3D/Objects/") && strings.HasSuffix(name, ".model") {
			models = append(models, name)
		}
	}
	if len(models) > 0 {
		pkg.members[modelRelsMember] = relations(models)
	}
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	for _, name := range sortedStrings(pkg.members) {
		f, err := w.Create(name)
		if err != nil {
			return nil, err
		}
		if _, err := f.Write(pkg.members[name]); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
