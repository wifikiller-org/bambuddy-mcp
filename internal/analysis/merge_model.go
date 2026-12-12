package analysis

import (
	"bytes"
	"crypto/sha256"
	"encoding/xml"
	"fmt"
	"io"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/wifikiller-org/bambuddy-mcp/internal/limits"
)

const mergeRoot = "3D/3dmodel.model"

type mergeModel struct {
	raw          []byte
	doc          *mergeElement
	resources    *mergeElement
	build        *mergeElement
	objects      map[int]*mergeElement
	dependencies map[int][]resourceNode
}

func readMergeModel(p *ProjectArchive, name string) (*mergeModel, error) {
	f := p.members[name]
	if f == nil || f.UncompressedSize64 > uint64(limits.Model.Value()) {
		return nil, fmt.Errorf("missing or oversized model %s", name)
	}
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	raw, err := io.ReadAll(io.LimitReader(r, int64(f.UncompressedSize64)+1))
	if err != nil || len(raw) != int(f.UncompressedSize64) {
		return nil, fmt.Errorf("unreadable model %s: %v", name, err)
	}
	model := &mergeModel{raw: raw, objects: map[int]*mergeElement{}, dependencies: map[int][]resourceNode{}}
	model.doc, err = mergeXML(raw, 3, nil)
	if err != nil || model.doc.Name != (xml.Name{Space: core3MF, Local: "model"}) {
		return nil, fmt.Errorf("%s is not supported core 3MF XML: %v", name, err)
	}
	for _, e := range model.doc.children {
		if e.Name.Space != core3MF {
			return nil, fmt.Errorf("%s contains an unsupported model element %s", name, e.Name.Local)
		}
		switch e.Name.Local {
		case "metadata":
		case "resources":
			if model.resources != nil || len(e.Attr) != 0 {
				return nil, fmt.Errorf("%s has ambiguous resources", name)
			}
			model.resources = e
		case "build":
			if model.build != nil {
				return nil, fmt.Errorf("%s has multiple build elements", name)
			}
			model.build = e
		default:
			return nil, fmt.Errorf("%s contains unsupported model element %s", name, e.Name.Local)
		}
	}
	if model.resources == nil || name == mergeRoot && model.build == nil || name != mergeRoot && model.build != nil && len(model.build.children) != 0 {
		return nil, fmt.Errorf("%s has unsupported resources/build structure", name)
	}
	for _, e := range model.resources.children {
		id, err := parseCanonicalInt(e.attr("id"), 1)
		if e.Name != (xml.Name{Space: core3MF, Local: "object"}) || err != nil || model.objects[id] != nil {
			return nil, fmt.Errorf("%s has an unsupported or duplicate resource %s %q", name, e.Name.Local, e.attr("id"))
		}
		model.objects[id] = e
	}
	return model, nil
}

type MergeResource struct {
	SourceMember string `json:"source_member"`
	SourceID     int    `json:"source_id"`
	ResultMember string `json:"result_member"`
	ResultID     int    `json:"result_id"`
}

type mergeModelNamespace struct {
	paths  map[string]string
	ids    map[resourceNode]int
	models map[string]*mergeModel
	meshes map[int]resourceNode
}

func scanMergeModel(name string, model *mergeModel, visit func([]*mergeElement, xml.StartElement, int, int) error) error {
	_, err := mergeXML(model.raw, 4, func(stack []*mergeElement, e xml.StartElement, start, end int) error {
		depth := len(stack)
		local := e.Name.Local
		parent := func(i int, want string) bool {
			return depth > i && stack[i] != nil && stack[i].Name.Local == want
		}
		allowed := e.Name.Space == core3MF && (depth == 0 && local == "model" ||
			depth == 1 && slices.Contains([]string{"metadata", "resources", "build"}, local) ||
			depth == 2 && (parent(1, "resources") && local == "object" || parent(1, "build") && local == "item") ||
			depth == 3 && parent(2, "object") && slices.Contains([]string{"mesh", "components", "metadatagroup"}, local) ||
			depth == 4 && (parent(3, "components") && local == "component" || parent(3, "mesh") && (local == "vertices" || local == "triangles") ||
				parent(3, "metadatagroup") && local == "metadata") ||
			depth == 5 && parent(3, "mesh") && (local == "vertex" || local == "triangle"))
		if !allowed {
			return fmt.Errorf("unsupported model XML element %s at depth %d", local, depth)
		}
		seen := map[xml.Name]bool{}
		for _, a := range e.Attr {
			if seen[a.Name] {
				return fmt.Errorf("duplicate XML attribute %s", a.Name.Local)
			}
			seen[a.Name] = true
			if !mergeModelAttribute(local, a.Name) {
				return fmt.Errorf("unsupported XML attribute %s on %s", a.Name.Local, local)
			}
		}
		return visit(stack, e, start, end)
	})
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

func mergeModelAttribute(tag string, attr xml.Name) bool {
	if attr.Space == "xmlns" || attr.Space == "" && attr.Local == "xmlns" || attr.Space == "http://www.w3.org/XML/1998/namespace" {
		return true
	}
	if attr.Space == prod3MF {
		return (attr.Local == "UUID" || attr.Local == "uuid") && slices.Contains([]string{"object", "build", "item", "component"}, tag) ||
			attr.Local == "path" && (tag == "component" || tag == "item")
	}
	if attr.Space != "" {
		return false
	}
	switch tag {
	case "model":
		return slices.Contains([]string{"unit", "requiredextensions", "recommendedextensions"}, attr.Local)
	case "metadata":
		return slices.Contains([]string{"name", "type", "preserve"}, attr.Local)
	case "object":
		return slices.Contains([]string{"id", "type", "name", "partnumber"}, attr.Local)
	case "item", "component":
		return slices.Contains([]string{"objectid", "transform", "printable", "partnumber"}, attr.Local)
	case "vertex":
		return slices.Contains([]string{"x", "y", "z"}, attr.Local)
	case "triangle":
		return slices.Contains([]string{"v1", "v2", "v3", "paint_color", "paint_supports", "paint_seam", "paint_fuzzy_skin", "face_property"}, attr.Local)
	}
	return false
}

func modelReference(member string, e xml.StartElement) (resourceNode, error) {
	id, err := parseCanonicalInt(attribute(e, "objectid"), 1)
	if err != nil {
		return resourceNode{}, err
	}
	ref := ""
	for _, a := range e.Attr {
		if a.Name == (xml.Name{Space: prod3MF, Local: "path"}) {
			ref = a.Value
		}
	}
	name := strings.TrimPrefix(componentPath("/"+member, ref), "/")
	return resourceNode{name, id}, nil
}

func mergeNamespace(p *ProjectArchive, source int, keep map[int]bool, nextID *int) (*mergeModelNamespace, []MergeResource, error) {
	n := &mergeModelNamespace{map[string]string{}, map[resourceNode]int{}, map[string]*mergeModel{}, map[int]resourceNode{}}
	for _, member := range sortedArchiveMembers(p) {
		if !strings.HasSuffix(member, ".model") {
			continue
		}
		if member != mergeRoot && !strings.HasPrefix(member, "3D/Objects/") {
			return nil, nil, fmt.Errorf("unsupported model member %s", member)
		}
		m, err := readMergeModel(p, member)
		if err != nil {
			return nil, nil, err
		}
		n.models[member] = m
		if err := scanMergeModel(member, m, func(stack []*mergeElement, e xml.StartElement, _, _ int) error {
			if e.Name.Local == "mesh" {
				id, _ := parseCanonicalInt(stack[2].attr("id"), 1)
				// Bambu Studio keys its mesh cache by numeric ID even across packages' model members.
				if other, exists := n.meshes[id]; exists && other.member != member {
					return fmt.Errorf("ambiguous native mesh ID %d in %s and %s", id, other.member, member)
				}
				n.meshes[id] = resourceNode{member, id}
			}
			if e.Name.Local == "component" {
				ref, err := modelReference(member, e)
				if err != nil {
					return err
				}
				id, err := parseCanonicalInt(stack[2].attr("id"), 1)
				if err != nil {
					return err
				}
				m.dependencies[id] = append(m.dependencies[id], ref)
			}
			return nil
		}); err != nil {
			return nil, nil, err
		}
	}
	var queue []resourceNode
	for id := range keep {
		queue = append(queue, resourceNode{mergeRoot, id})
	}
	reachable := map[resourceNode]bool{}
	for len(queue) > 0 {
		ref := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		if reachable[ref] {
			continue
		}
		m := n.models[ref.member]
		if m == nil || m.objects[ref.id] == nil {
			return nil, nil, fmt.Errorf("unresolved resource %s:%d", ref.member, ref.id)
		}
		reachable[ref] = true
		queue = append(queue, m.dependencies[ref.id]...)
	}
	var mapping []MergeResource
	for _, member := range sortedArchiveMembers(p) {
		m := n.models[member]
		if m == nil {
			continue
		}
		for _, e := range m.resources.children {
			id, _ := parseCanonicalInt(e.attr("id"), 1)
			ref := resourceNode{member, id}
			if !reachable[ref] {
				continue
			}
			target := mergeRoot
			if member != mergeRoot {
				target = path.Join("3D/Objects", fmt.Sprintf("source_%d", source), strings.TrimPrefix(member, "3D/Objects/"))
			}
			n.paths[member] = target
			(*nextID)++
			n.ids[ref] = *nextID
			mapping = append(mapping, MergeResource{member, id, target, *nextID})
		}
	}
	return n, mapping, nil
}

func mergeUUID(source int, kind, old string) string {
	hash := sha256.Sum256(fmt.Appendf(nil, "bambuddy-merge:%d:%s:%s", source, kind, old))
	hash[6] = hash[6]&0x0f | 0x50
	hash[8] = hash[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", hash[:4], hash[4:6], hash[6:8], hash[8:10], hash[10:16])
}

func (n *mergeModelNamespace) rewrite(source int, name string, keep map[int]bool, moves map[int]matrix, filaments []int) ([]byte, *mergeModel, error) {
	m := n.models[name]
	raw := m.raw
	item := 0
	var edits []layoutEdit
	for id, object := range m.objects {
		if n.ids[resourceNode{name, id}] == 0 {
			edits = append(edits, layoutEdit{object.span(), nil})
		}
	}
	if m.build != nil {
		for i, item := range m.build.children {
			if !keep[i+1] {
				edits = append(edits, layoutEdit{item.span(), nil})
			}
		}
	}
	err := scanMergeModel(name, m, func(stack []*mergeElement, e xml.StartElement, start, end int) error {
		if e.Name.Local == "item" {
			item++
			if !keep[item] {
				return nil
			}
		}
		if len(stack) >= 3 && stack[2] != nil && stack[2].Name.Local == "object" {
			id, _ := parseCanonicalInt(stack[2].attr("id"), 1)
			if n.ids[resourceNode{name, id}] == 0 {
				return nil
			}
		}
		patch := func(key, value string) error {
			edit, err := xmlValue(raw, start, end, key, value)
			if err == nil {
				edits = append(edits, edit)
			}
			return err
		}
		switch e.Name.Local {
		case "object":
			id, _ := parseCanonicalInt(attribute(e, "id"), 1)
			target := n.ids[resourceNode{name, id}]
			if target == 0 {
				return nil
			}
			if err := patch("id", strconv.Itoa(target)); err != nil {
				return err
			}
		case "component", "item":
			ref, err := modelReference(name, e)
			if err != nil || n.ids[ref] == 0 {
				return fmt.Errorf("unresolved %s resource %v", e.Name.Local, ref)
			}
			if err := patch("objectid", strconv.Itoa(n.ids[ref])); err != nil {
				return err
			}
			for _, a := range e.Attr {
				if a.Name == (xml.Name{Space: prod3MF, Local: "path"}) {
					if err := patch("p:path", "/"+n.paths[ref.member]); err != nil {
						return err
					}
				}
			}
		case "triangle":
			if value := attribute(e, "paint_color"); value != "" {
				color, err := remapColorPaint(value, filaments)
				if err != nil {
					return err
				}
				if color != value {
					return patch("paint_color", color)
				}
			}
		}
		for _, a := range e.Attr {
			if a.Name.Space == prod3MF && (a.Name.Local == "UUID" || a.Name.Local == "uuid") {
				if err := patch("p:"+a.Name.Local, mergeUUID(source, fmt.Sprintf("%s:%d", name, start), a.Value)); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	data, err := applyLayoutEdits(raw, edits)
	if err != nil {
		return nil, nil, err
	}
	if name == mergeRoot && len(moves) > 0 {
		data, err = rewriteBuildTransforms(data, moves)
		if err != nil {
			return nil, nil, err
		}
	}
	doc, err := mergeXML(data, 2, nil)
	if err != nil {
		return nil, nil, err
	}
	result := &mergeModel{doc: doc}
	for _, e := range doc.children {
		switch e.Name.Local {
		case "resources":
			result.resources = e
		case "build":
			result.build = e
		}
	}
	return data, result, nil
}

func mergeInner(raw []byte, node *mergeElement) []byte {
	if node == nil || node.closeAt < node.openEnd {
		return nil
	}
	return raw[node.openEnd:node.closeAt]
}

func mergeModelHeader(m *mergeModel) ([]byte, error) {
	// Root attributes carry declarations for every fragment copied into the
	// common root. Never append a fragment under different bindings.
	header := bytes.Clone(m.raw[m.doc.start:m.doc.openEnd])
	for _, e := range m.doc.children {
		if e.Name.Local == "metadata" {
			header = append(header, m.raw[e.start:e.end]...)
		}
	}
	if len(header) == 0 {
		return nil, fmt.Errorf("empty model header")
	}
	return header, nil
}
