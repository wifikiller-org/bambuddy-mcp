package analysis

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"strings"
)

const coreModelNamespace = "http://schemas.microsoft.com/3dmanufacturing/core/2015/02"

var bambuVersion = regexp.MustCompile(`^[0-9]{2}\.[0-9]{2}\.[0-9]{2}\.[0-9]{2}$`)

type bambuProjectMarker struct {
	application    string
	hasApplication bool
	version        string
	resourcesAt    int
}

func readBambuProjectMarker(raw []byte) (bambuProjectMarker, error) {
	var out bambuProjectMarker
	d := xml.NewDecoder(bytes.NewReader(raw))
	depth := 0
	for {
		offset := int(d.InputOffset())
		token, err := d.Token()
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return out, err
		}
		switch node := token.(type) {
		case xml.StartElement:
			if depth == 0 && node.Name != (xml.Name{Space: coreModelNamespace, Local: "model"}) {
				return out, fmt.Errorf("unsupported 3MF model namespace")
			}
			if depth == 1 && node.Name.Space == coreModelNamespace {
				switch node.Name.Local {
				case "resources":
					out.resourcesAt = offset
				case "metadata":
					key := attribute(node, "name")
					if key == "Application" || key == "BambuStudio:3mfVersion" || key == "bamboo_slicer:Version3mf" {
						var value string
						if err := d.DecodeElement(&value, &node); err != nil {
							return out, err
						}
						if key == "Application" {
							if out.hasApplication {
								return out, fmt.Errorf("ambiguous 3MF Application metadata")
							}
							out.application, out.hasApplication = value, true
						} else {
							if out.version != "" && out.version != value {
								return out, fmt.Errorf("ambiguous Bambu 3MF format version")
							}
							out.version = value
						}
						continue
					}
				}
			}
			depth++
		case xml.EndElement:
			depth--
		}
	}
}

func (m bambuProjectMarker) recognized() bool {
	return strings.HasPrefix(m.application, "BambuStudio-") && bambuVersion.MatchString(strings.TrimPrefix(m.application, "BambuStudio-"))
}

// A generator-less Bambu-format project is otherwise imported by the CLI as a
// generic model. Only explicit, hash-checked project-copy operations can add
// the marker, and the declared project schema version provides its value.
func normalizeBambuProject(archive *ProjectArchive, layout InstanceLayout) (map[string][]byte, error) {
	name := strings.TrimPrefix(rootModel, "/")
	raw, err := archive.Read(name)
	if err != nil {
		return nil, err
	}
	marker, err := readBambuProjectMarker(raw)
	if err != nil {
		return nil, err
	}
	if marker.hasApplication || marker.version != "1" || marker.resourcesAt < 1 || len(layout.Plates) < 2 || len(layout.Instances) == 0 {
		return nil, fmt.Errorf("layout normalization requires a multi-plate Bambu format 1 project without an Application entry")
	}
	for _, instance := range layout.Instances {
		if instance.PlateID == nil || instance.PlatePosition == nil {
			return nil, fmt.Errorf("all instances must have verified plate assignments and coordinate systems")
		}
	}
	cfg, err := ReadProjectConfig(archive)
	if err != nil {
		return nil, err
	}
	var version, printer string
	if json.Unmarshal(cfg["version"], &version) != nil || !bambuVersion.MatchString(version) ||
		json.Unmarshal(cfg["printer_settings_id"], &printer) != nil || !strings.HasPrefix(printer, "Bambu Lab ") {
		return nil, fmt.Errorf("Bambu project version and printer preset required")
	}
	insert := fmt.Appendf(nil, "<metadata name=\"Application\">BambuStudio-%s</metadata>", version)
	updated := make([]byte, 0, len(raw)+len(insert))
	updated = append(updated, raw[:marker.resourcesAt]...)
	updated = append(updated, insert...)
	updated = append(updated, raw[marker.resourcesAt:]...)
	return map[string][]byte{name: updated}, nil
}
