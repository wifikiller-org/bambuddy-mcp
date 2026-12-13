package analysis

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
)

const (
	cutMember  = "Metadata/cut_information.xml"
	brimMember = "Metadata/brim_ear_points.txt"
)

type positionEntry struct {
	id   int
	raw  []byte
	node *mergeElement
}

func readPositionEntries(name string, raw []byte) (string, []positionEntry, error) {
	var entries []positionEntry
	header := ""
	if strings.HasSuffix(name, ".xml") {
		root, err := mergeXML(raw, 2, nil)
		if err != nil || root.Name != (xml.Name{Local: "objects"}) || len(root.Attr) != 0 {
			return "", nil, fmt.Errorf("%s: unreadable or unsupported positional XML: %v", name, err)
		}
		for _, n := range root.children {
			id, err := parseCanonicalInt(n.attr("id"), 1)
			if n.Name != (xml.Name{Local: "object"}) || err != nil {
				return "", nil, fmt.Errorf("%s: unexpected element or invalid ID", name)
			}
			entries = append(entries, positionEntry{id, raw, n})
		}
	} else {
		for i, line := range bytes.Split(raw, []byte{'\n'}) {
			line = bytes.TrimSuffix(line, []byte{'\r'})
			if i == 0 && name == brimMember && (string(line) == "brim_points_format_version=1" || string(line) == "brim_points_format_version=0") {
				header = string(line)
				continue
			}
			if len(bytes.TrimSpace(line)) == 0 {
				continue
			}
			match := positionalTextEntry.FindSubmatchIndex(line)
			if match == nil {
				return "", nil, fmt.Errorf("%s contains an unrecognised entry", name)
			}
			id, err := parseCanonicalInt(string(line[match[2]:match[3]]), 1)
			if err != nil {
				return "", nil, fmt.Errorf("%s: %w", name, err)
			}
			value := string(line[match[1]:])
			fields := strings.Split(value, ";")
			group := 2
			if name == brimMember {
				fields = strings.Split(value, " ")
				group = 4
				if strings.HasSuffix(header, "=1") {
					group = 5
				}
			}
			if len(fields)%group != 0 {
				return "", nil, fmt.Errorf("%s has an incomplete positional entry", name)
			}
			for _, f := range fields {
				n, err := strconv.ParseFloat(f, 64)
				if err != nil || math.IsInf(n, 0) || math.IsNaN(n) {
					return "", nil, fmt.Errorf("%s has invalid numeric positional data", name)
				}
			}
			entries = append(entries, positionEntry{id, line, nil})
		}
	}
	return header, entries, nil
}

func buildObjectPositions(layout InstanceLayout, keep map[int]bool, start int) (map[int]int, int) {
	positions, seen := map[int]int{}, map[int]int{}
	retained := map[int]bool{}
	for _, in := range layout.Instances {
		if seen[in.ObjectID] == 0 {
			seen[in.ObjectID] = len(seen) + 1
		}
		if (keep == nil || keep[in.BuildItem]) && !retained[in.ObjectID] {
			start++
			positions[seen[in.ObjectID]] = start
			retained[in.ObjectID] = true
		}
	}
	return positions, start
}

func positionEntryBytes(entry positionEntry, to int, edits []layoutEdit) ([]byte, error) {
	if entry.node == nil {
		_, payload, _ := bytes.Cut(entry.raw, []byte("|"))
		return fmt.Appendf(nil, "object_id=%d|%s\n", to, payload), nil
	}
	if err := appendXMLPatch(&edits, entry.raw, entry.node, "id", strconv.Itoa(to)); err != nil {
		return nil, err
	}
	return editFragment(entry.raw, entry.node.span(), edits)
}

func positionDocument(name, header string, rows [][]byte) []byte {
	body := bytes.Join(rows, nil)
	if strings.HasSuffix(name, ".xml") {
		return bytes.Join([][]byte{[]byte(`<?xml version="1.0" encoding="UTF-8"?><objects>`), body, []byte("</objects>")}, nil)
	}
	if header != "" {
		return append([]byte(header+"\n"), body...)
	}
	return body
}

func remapPositionEntries(name string, raw []byte, mapping map[int]int, count int,
	adjust func(positionEntry) ([]layoutEdit, error)) (string, [][]byte, []int, error) {
	header, entries, err := readPositionEntries(name, raw)
	if err != nil {
		return "", nil, nil, err
	}
	var rows [][]byte
	var dropped []int
	seen := map[int]bool{}
	for _, entry := range entries {
		if entry.id > count || seen[entry.id] {
			return "", nil, nil, fmt.Errorf("%s has unresolved or duplicate object position %d", name, entry.id)
		}
		seen[entry.id] = true
		if mapping[entry.id] == 0 {
			dropped = append(dropped, entry.id)
			continue
		}
		var edits []layoutEdit
		if adjust != nil {
			edits, err = adjust(entry)
			if err != nil {
				return "", nil, nil, fmt.Errorf("%s: %w", name, err)
			}
		}
		row, err := positionEntryBytes(entry, mapping[entry.id], edits)
		if err != nil {
			return "", nil, nil, err
		}
		rows = append(rows, row)
	}
	return header, rows, dropped, nil
}

func mergeSequence(raw []byte, plateMap map[int]int, count int, filaments []int, out map[string]json.RawMessage, join func(int, string, string) error) error {
	doc, err := readJSONObject(raw)
	if err != nil {
		return err
	}
	for _, key := range mergeKeys([]map[string]json.RawMessage{doc}) {
		id, err := parseCanonicalInt(strings.TrimPrefix(key, "plate_"), 1)
		if !strings.HasPrefix(key, "plate_") || err != nil || id > count {
			return fmt.Errorf("unknown filament sequence plate %s", key)
		}
		target := plateMap[id]
		if target == 0 {
			continue
		}
		row, err := readJSONObject(doc[key])
		if err != nil {
			return err
		}
		for k, value := range row {
			var v []int
			if err := json.Unmarshal(value, &v); err != nil || v == nil {
				return fmt.Errorf("invalid %s in %s", k, key)
			}
			switch k {
			case "sequence", "filament_sequence":
				if row["sequence"] != nil && row["filament_sequence"] != nil {
					return fmt.Errorf("ambiguous filament sequence in %s", key)
				}
				for i, n := range v {
					if n < 1 || n >= len(filaments) {
						return fmt.Errorf("invalid filament %d in %s", n, key)
					}
					if filaments[n] <= 0 {
						return fmt.Errorf("filament %d in %s is used but not mapped", n, key)
					}
					v[i] = filaments[n]
				}
			case "nozzle_sequence":
				for _, n := range v {
					if n < 0 {
						return fmt.Errorf("invalid nozzle %d in %s", n, key)
					}
				}
			case "optimal_assignment":
				if len(v) != 0 && !identityFilaments(filaments) {
					return fmt.Errorf("cannot remap optimal nozzle assignment in %s", key)
				}
			default:
				return fmt.Errorf("unknown sequence field %q", k)
			}
			row[k], err = json.Marshal(v)
			if err != nil {
				return err
			}
		}
		dest := "plate_" + strconv.Itoa(target)
		encoded, err := json.Marshal(row)
		if err != nil {
			return err
		}
		if err := join(target, filamentSequenceMember, string(encoded)); err != nil {
			return err
		}
		out[dest] = encoded
	}
	return nil
}

func readOptionalSequence(p *ProjectArchive, plate int) (bool, error) {
	if p.members[filamentSequenceMember] == nil {
		return false, nil
	}
	raw, err := p.Read(filamentSequenceMember)
	if err != nil {
		return false, err
	}
	doc, err := readJSONObject(raw)
	return doc["plate_"+strconv.Itoa(plate)] != nil, err
}

func remapMergePositionPayload(name string, entry positionEntry, filaments []int, cutIDs map[int]int, nextCut *int) ([]layoutEdit, error) {
	if entry.node == nil {
		return nil, nil
	}
	raw := entry.raw[entry.node.start:entry.node.end]
	node, err := mergeXML(raw, 4, nil)
	if err != nil {
		return nil, err
	}
	var edits []layoutEdit
	switch name {
	case cutMember:
		seen := map[string]bool{}
		for _, child := range node.children {
			if child.Name.Space != "" || seen[child.Name.Local] {
				return nil, fmt.Errorf("unknown or duplicate cut element %s", child.Name.Local)
			}
			seen[child.Name.Local] = true
			switch child.Name.Local {
			case "cut_id":
				id, err := parseCanonicalInt(child.attr("id"), 0)
				if err != nil || len(child.children) != 0 {
					return nil, fmt.Errorf("invalid cut ID")
				}
				if id == 0 {
					continue
				}
				if cutIDs[id] == 0 {
					(*nextCut)++
					cutIDs[id] = *nextCut
				}
				if err := appendXMLPatch(&edits, raw, child, "id", strconv.Itoa(cutIDs[id])); err != nil {
					return nil, err
				}
			case "connectors":
				for _, connector := range child.children {
					if connector.Name != (xml.Name{Local: "connector"}) || len(connector.children) != 0 {
						return nil, fmt.Errorf("unknown cut connector element %s", connector.Name.Local)
					}
					if _, err := parseCanonicalInt(connector.attr("volume_id"), 0); err != nil {
						return nil, fmt.Errorf("invalid cut connector volume index")
					}
				}
			default:
				return nil, fmt.Errorf("unknown cut metadata %s", child.Name.Local)
			}
		}
		if !seen["cut_id"] {
			return nil, fmt.Errorf("missing cut ID")
		}
	case "Metadata/layer_config_ranges.xml":
		for _, child := range node.children {
			if child.Name != (xml.Name{Local: "range"}) {
				return nil, fmt.Errorf("unknown layer range element %s", child.Name.Local)
			}
			lo, e1 := strconv.ParseFloat(child.attr("min_z"), 64)
			hi, e2 := strconv.ParseFloat(child.attr("max_z"), 64)
			if e1 != nil || e2 != nil || math.IsNaN(lo) || math.IsNaN(hi) || math.IsInf(lo, 0) || math.IsInf(hi, 0) || lo > hi {
				return nil, fmt.Errorf("invalid layer height range")
			}
			for _, opt := range child.children {
				key := opt.attr("opt_key")
				if opt.Name != (xml.Name{Local: "option"}) || key == "" || len(opt.children) != 0 {
					return nil, fmt.Errorf("unknown layer range option")
				}
				if slices.Contains([]string{"extruder", "support_filament", "support_interface_filament"}, key) {
					mapped, err := mergeFilamentID(string(bytes.TrimSpace(mergeInner(raw, opt))), filaments)
					if err != nil {
						return nil, err
					}
					edits = append(edits, layoutEdit{xmlSpan{opt.openEnd, opt.closeAt}, []byte(mapped)})
				} else if !identityFilaments(filaments) && (strings.Contains(key, "filament") || strings.Contains(key, "extruder")) {
					return nil, fmt.Errorf("cannot remap layer range setting %s", key)
				}
			}
		}
	}
	for i := range edits {
		edits[i].start += entry.node.start
		edits[i].end += entry.node.start
	}
	return edits, nil
}
