package analysis

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
)

const (
	core3MF = "http://schemas.microsoft.com/3dmanufacturing/core/2015/02"
	prod3MF = "http://schemas.microsoft.com/3dmanufacturing/production/2015/06"
)

type mergeElement struct {
	xml.StartElement
	start, openEnd, closeAt, end int
	children                     []*mergeElement
}

// Keep byte spans rather than serializing XML with encoding/xml, which loses
// the prefix bindings used by 3MF's requiredextensions and metadata names.
func mergeXML(raw []byte, levels int, visit func([]*mergeElement, xml.StartElement, int, int) error) (*mergeElement, error) {
	d := xml.NewDecoder(bytes.NewReader(raw))
	var root *mergeElement
	var stack []*mergeElement
	for {
		start := int(d.InputOffset())
		t, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		end := int(d.InputOffset())
		switch e := t.(type) {
		case xml.StartElement:
			if len(stack) >= 64 || len(stack) == 0 && root != nil {
				return nil, fmt.Errorf("invalid XML nesting or multiple roots")
			}
			if visit != nil {
				if err := visit(stack, e, start, end); err != nil {
					return nil, err
				}
			}
			if len(stack) < levels {
				n := &mergeElement{StartElement: xml.CopyToken(e).(xml.StartElement), start: start, openEnd: end}
				if len(stack) == 0 {
					root = n
				} else {
					p := stack[len(stack)-1]
					p.children = append(p.children, n)
				}
				stack = append(stack, n)
			} else {
				stack = append(stack, nil)
			}
		case xml.EndElement:
			n := stack[len(stack)-1]
			if n != nil {
				n.closeAt, n.end = start, end
			}
			stack = stack[:len(stack)-1]
		case xml.Directive:
			return nil, fmt.Errorf("XML directives are unsupported")
		case xml.CharData:
			if len(stack) == 0 && len(bytes.TrimSpace(e)) != 0 {
				return nil, fmt.Errorf("text outside XML root")
			}
		}
	}
	if root == nil {
		return nil, fmt.Errorf("missing XML root")
	}
	return root, nil
}

func validateUniqueXMLAttributes(e xml.StartElement) error {
	seen := make(map[xml.Name]bool, len(e.Attr))
	for _, a := range e.Attr {
		if a.Name.Space == "xmlns" && a.Value == "" {
			return fmt.Errorf("XML namespace prefix %q has an empty binding on <%s>", a.Name.Local, e.Name.Local)
		}
		if seen[a.Name] {
			return fmt.Errorf("duplicate XML attribute %q on <%s>", a.Name.Local, e.Name.Local)
		}
		seen[a.Name] = true
	}
	return nil
}

// Decode Bambu metadata without letting encoding/xml match namespaced
// extensions by local name alone.
func decodeEvidenceXML(raw []byte, root string, out any) error {
	tokens := &evidenceXMLTokens{decoder: xml.NewDecoder(bytes.NewReader(raw)), root: root}
	d := xml.NewTokenDecoder(tokens)
	if err := d.Decode(out); err != nil {
		return err
	}
	for {
		if _, err := d.Token(); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}

type evidenceXMLTokens struct {
	decoder             *xml.Decoder
	root                string
	depth, foreignDepth int
	seenRoot            bool
}

func (r *evidenceXMLTokens) Token() (xml.Token, error) {
	for {
		token, err := r.decoder.Token()
		if err != nil {
			return nil, err
		}
		switch e := token.(type) {
		case xml.StartElement:
			if r.depth == 0 {
				if r.seenRoot || e.Name != (xml.Name{Local: r.root}) {
					return nil, fmt.Errorf("expected a single unqualified <%s> XML root, found %+v", r.root, e.Name)
				}
				r.seenRoot = true
			}
			if r.depth >= 64 {
				return nil, fmt.Errorf("XML nesting limit exceeded")
			}
			if err := validateUniqueXMLAttributes(e); err != nil {
				return nil, err
			}
			r.depth++
			if r.foreignDepth == 0 && e.Name.Space != "" {
				r.foreignDepth = r.depth
			}
			if r.foreignDepth == 0 {
				hasQualifiedValue := e.Name.Local == "metadata" && slices.ContainsFunc(e.Attr, func(a xml.Attr) bool {
					return a.Name.Local == "value" && a.Name.Space != "" && a.Name.Space != "xmlns"
				})
				e.Attr = slices.DeleteFunc(e.Attr, func(a xml.Attr) bool {
					return a.Name.Space != "" || a.Name.Local == "xmlns"
				})
				if hasQualifiedValue && attribute(e, "key") != "" &&
					!slices.ContainsFunc(e.Attr, func(a xml.Attr) bool { return a.Name.Local == "value" }) {
					return nil, fmt.Errorf("XML metadata %q lacks an unqualified value attribute", attribute(e, "key"))
				}
				return e, nil
			}
		case xml.EndElement:
			depth := r.depth
			r.depth--
			if r.foreignDepth == 0 {
				return e, nil
			}
			if r.foreignDepth == depth {
				r.foreignDepth = 0
			}
		case xml.Directive:
			return nil, fmt.Errorf("XML directives are unsupported")
		default:
			if text, ok := token.(xml.CharData); ok && r.depth == 0 && len(bytes.TrimSpace(text)) != 0 {
				return nil, fmt.Errorf("text outside XML root")
			}
			if r.foreignDepth == 0 {
				return token, nil
			}
		}
	}
}

func xmlValue(raw []byte, start, end int, key, value string) (layoutEdit, error) {
	a, b, err := layoutAttributeRange(raw[start:end], key)
	if err != nil || a < 0 {
		return layoutEdit{}, fmt.Errorf("missing or ambiguous XML attribute %s", key)
	}
	var escaped bytes.Buffer
	if err := xml.EscapeText(&escaped, []byte(value)); err != nil {
		return layoutEdit{}, err
	}
	return layoutEdit{xmlSpan{start + a, start + b}, escaped.Bytes()}, nil
}

func (n *mergeElement) patch(raw []byte, key, value string) (layoutEdit, error) {
	return xmlValue(raw, n.start, n.openEnd, key, value)
}

func (n *mergeElement) span() xmlSpan { return xmlSpan{n.start, n.end} }

func (n *mergeElement) attr(key string) string { return attribute(n.StartElement, key) }

func (n *mergeElement) metadata() (map[string]*mergeElement, error) {
	m := map[string]*mergeElement{}
	for _, c := range n.children {
		if c.Name == (xml.Name{Local: "metadata"}) {
			k := c.attr("key")
			// Some Bambu projects retain unnamed metadata nodes. They carry no
			// reference and are preserved byte-for-byte by the merge.
			if k == "" {
				continue
			}
			if m[k] != nil {
				return nil, fmt.Errorf("missing or duplicate metadata key %q", k)
			}
			m[k] = c
		}
	}
	return m, nil
}

func metadataValue(m map[string]*mergeElement, key string) string {
	if n := m[key]; n != nil {
		return n.attr("value")
	}
	return ""
}

func appendXMLPatch(edits *[]layoutEdit, raw []byte, n *mergeElement, key, value string) error {
	e, err := n.patch(raw, key, value)
	if err == nil {
		*edits = append(*edits, e)
	}
	return err
}

func editFragment(raw []byte, span xmlSpan, edits []layoutEdit) ([]byte, error) {
	for i := range edits {
		edits[i].start -= span.start
		edits[i].end -= span.start
	}
	return applyLayoutEdits(raw[span.start:span.end], edits)
}

// Bambu's color paint is a reversed hexadecimal subdivision tree. Leaf
// states are one-based filament positions; split and non-color paint are
// independent of the filament table.
func remapColorPaint(value string, filaments []int) (string, error) {
	const hex = "0123456789ABCDEF"
	at := len(value)
	next := func() (int, error) {
		if at > 0 {
			at--
			if n := strings.IndexByte(hex, value[at]); n >= 0 {
				return n, nil
			}
		}
		return 0, fmt.Errorf("invalid color paint stream")
	}
	var out []byte
	pending := 1
	for pending > 0 {
		pending--
		n, err := next()
		if err != nil {
			return "", err
		}
		if sides := n & 3; sides != 0 {
			if n>>2 == 3 {
				return "", fmt.Errorf("invalid color paint split")
			}
			pending += sides + 1
			out = append(out, hex[n])
			continue
		}
		state := n >> 2
		if state == 3 {
			for {
				ext, err := next()
				if err != nil {
					return "", err
				}
				state += ext
				if ext != 15 {
					break
				}
			}
		}
		if state >= len(filaments) {
			return "", fmt.Errorf("color paint references unknown filament %d", state)
		}
		if state > 0 && filaments[state] <= 0 {
			return "", fmt.Errorf("color paint uses unmapped filament %d", state)
		}
		state = filaments[state]
		if state < 3 {
			out = append(out, hex[state<<2])
		} else {
			out = append(out, 'C')
			state -= 3
			for state >= 15 {
				out = append(out, 'F')
				state -= 15
			}
			out = append(out, hex[state])
		}
	}
	if at != 0 {
		return "", fmt.Errorf("trailing color paint data")
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return string(out), nil
}

func mergeFilamentID(raw string, mapping []int) (string, error) {
	n, err := parseCanonicalInt(raw, 0)
	if err != nil || n >= len(mapping) {
		return "", fmt.Errorf("invalid filament reference %q", raw)
	}
	if n > 0 && mapping[n] <= 0 {
		return "", fmt.Errorf("filament position %d is used but not mapped", n)
	}
	return strconv.Itoa(mapping[n]), nil
}
