package testfixtures

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// Prism is a convex XY polygon, counter-clockwise, extruded from Z0 to Z1.
type Prism struct {
	Points [][2]float64
	Z0, Z1 float64
}

func Box(x0, y0, x1, y1, height float64) Prism {
	return Prism{[][2]float64{{x0, y0}, {x1, y0}, {x1, y1}, {x0, y1}}, 0, height}
}

func Disc(cx, cy, r float64, segments int, height float64) Prism {
	p := Prism{Z1: height}
	for i := range segments {
		a := 2 * math.Pi * float64(i) / float64(segments)
		p.Points = append(p.Points, [2]float64{cx + r*math.Cos(a), cy + r*math.Sin(a)})
	}
	return p
}

// CShape is an open C of outer width w and depth d with wall thickness t,
// centred on the origin and open towards +X.
func CShape(w, d, t, height float64) []Prism {
	x0, y0 := -w/2, -d/2
	return []Prism{
		Box(x0, y0, x0+t, y0+d, height),
		Box(x0+t, y0, x0+w, y0+t, height),
		Box(x0+t, y0+d-t, x0+w, y0+d, height),
	}
}

func f(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// MeshObject writes the prisms as one closed-part mesh object.
func MeshObject(id int, parts []Prism, paint bool) string {
	var v, t strings.Builder
	n := 0
	for _, p := range parts {
		k := len(p.Points)
		for _, z := range []float64{p.Z0, p.Z1} {
			for _, q := range p.Points {
				fmt.Fprintf(&v, `<vertex x="%s" y="%s" z="%s"/>`, f(q[0]), f(q[1]), f(z))
			}
		}
		attr := ""
		if paint {
			attr = ` paint_color="8"`
		}
		for i := 1; i+1 < k; i++ {
			fmt.Fprintf(&t, `<triangle v1="%d" v2="%d" v3="%d"/>`, n, n+i+1, n+i)
			fmt.Fprintf(&t, `<triangle v1="%d" v2="%d" v3="%d"%s/>`, n+k, n+k+i, n+k+i+1, attr)
		}
		for i := range k {
			j := (i + 1) % k
			fmt.Fprintf(&t, `<triangle v1="%d" v2="%d" v3="%d"/><triangle v1="%d" v2="%d" v3="%d"/>`, n+i, n+j, n+k+j, n+i, n+k+j, n+k+i)
		}
		n += 2 * k
	}
	return fmt.Sprintf(`<object id="%d" type="model"><mesh><vertices>%s</vertices><triangles>%s</triangles></mesh></object>`, id, v.String(), t.String())
}

type ArrangeObject struct {
	Name     string
	Parts    []Prism
	Paint    bool
	Extruder int
	Settings map[string]string
}

type ArrangeInstance struct {
	Object        int
	X, Y, Z, RotZ float64
	Plate         int
	MirrorY       bool
	Linear        string
}

// PlateOrigin follows the Bambu Studio plate grid for a 256 mm bed.
func PlateOrigin(plate, plates int) (float64, float64) {
	columns := int(math.Ceil(math.Sqrt(float64(plates))))
	i := plate - 1
	return float64(i%columns) * 1.2 * 256, -float64(i/columns) * 1.2 * 256
}

// ArrangeProject builds an unsliced Bambu-style project. Root object IDs are
// 2, 4, 6, ... and reference one mesh model per object. settings override
// project_settings.config keys (raw JSON values).
func ArrangeProject(objects []ArrangeObject, instances []ArrangeInstance, plates int, settings map[string]string) map[string]string {
	var resources, build, rels strings.Builder
	members := map[string]string{}
	for i, o := range objects {
		name := fmt.Sprintf("3D/Objects/object_%d.model", i+1)
		members[name] = subModel(MeshObject(1, o.Parts, o.Paint))
		fmt.Fprintf(&resources, `<object id="%d" p:UUID="%08d-61cb-4c03-9d28-80fed5dfa1dc" type="model"><components><component p:path="/%s" objectid="1" transform="1 0 0 0 1 0 0 0 1 0 0 0"/></components></object>`, 2*(i+1), i+1, name)
		fmt.Fprintf(&rels, `<Relationship Target="/%s" Id="rel-%d" Type="http://schemas.microsoft.com/3dmanufacturing/2013/01/3dmodel"/>`, name, i+1)
	}
	type entry struct {
		object, ordinal, identify int
		transform                 string
	}
	byPlate := map[int][]entry{}
	ordinals := map[int]int{}
	for i, in := range instances {
		ox, oy := PlateOrigin(in.Plate, plates)
		s, c := math.Sincos(in.RotZ * math.Pi / 180)
		if math.Mod(in.RotZ, 90) == 0 {
			s, c = math.Round(s), math.Round(c)
		}
		if in.MirrorY {
			in.Linear = fmt.Sprintf("%s %s 0 %s %s 0 0 0 1", f(c), f(s), f(s), f(-c))
		}
		if in.Linear == "" {
			in.Linear = fmt.Sprintf("%s %s 0 %s %s 0 0 0 1", f(c), f(s), f(-s), f(c))
		}
		tr := fmt.Sprintf("%s %s %s %s", in.Linear, f(ox+in.X), f(oy+in.Y), f(in.Z))
		id := 2 * (in.Object + 1)
		fmt.Fprintf(&build, `<item objectid="%d" p:UUID="%08d-b1ec-4553-aec9-835e5b724bb4" transform="%s" printable="1"/>`, id, i+1, tr)
		byPlate[in.Plate] = append(byPlate[in.Plate], entry{id, ordinals[id], 101 + i, tr})
		ordinals[id]++
	}
	members["3D/3dmodel.model"] = `<?xml version="1.0" encoding="UTF-8"?>
<model unit="millimeter" xml:lang="en-US" xmlns="http://schemas.microsoft.com/3dmanufacturing/core/2015/02" xmlns:BambuStudio="http://schemas.bambulab.com/package/2021" xmlns:p="http://schemas.microsoft.com/3dmanufacturing/production/2015/06" requiredextensions="p">
 <metadata name="Application">BambuStudio-02.08.02.61</metadata>
 <metadata name="BambuStudio:3mfVersion">1</metadata>
 <resources>` + resources.String() + `</resources>
 <build p:UUID="2c7c17d8-22b5-4d84-8835-1976022ea369">` + build.String() + `
 </build>
</model>`
	var config, assemble strings.Builder
	config.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<config>\n")
	for i, o := range objects {
		extruder := max(1, o.Extruder)
		fmt.Fprintf(&config, `<object id="%d"><metadata key="name" value="%s"/><metadata key="extruder" value="%d"/>`, 2*(i+1), o.Name, extruder)
		keys := make([]string, 0, len(o.Settings))
		for k := range o.Settings {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&config, `<metadata key="%s" value="%s"/>`, k, o.Settings[k])
		}
		fmt.Fprintf(&config, `<part id="1" subtype="normal_part"><metadata key="name" value="%s"/></part></object>`+"\n", o.Name)
	}
	for plate := 1; plate <= plates; plate++ {
		fmt.Fprintf(&config, `<plate><metadata key="plater_id" value="%d"/><metadata key="plater_name" value="Plate %d"/><metadata key="locked" value="false"/><metadata key="thumbnail_file" value="Metadata/plate_%d.png"/>`, plate, plate, plate)
		for _, e := range byPlate[plate] {
			fmt.Fprintf(&config, `<model_instance><metadata key="object_id" value="%d"/><metadata key="instance_id" value="%d"/><metadata key="identify_id" value="%d"/></model_instance>`, e.object, e.ordinal, e.identify)
			fmt.Fprintf(&assemble, `<assemble_item object_id="%d" instance_id="%d" transform="%s" offset="0 0 0"/>`, e.object, e.ordinal, e.transform)
		}
		config.WriteString("</plate>\n")
	}
	config.WriteString("<assemble>" + assemble.String() + "</assemble>\n</config>")
	members["Metadata/model_settings.config"] = config.String()
	project := map[string]string{
		"version": `"02.08.02.61"`, "printer_settings_id": `"Bambu Lab A1 0.4 nozzle"`, "print_settings_id": `"0.20mm Standard @BBL A1"`,
		"printable_area": `["0x0","256x0","256x256","0x256"]`, "printable_height": `"256"`, "bed_exclude_area": `["0x0"]`,
		"filament_colour": `["#1E90FF"]`, "nozzle_diameter": `["0.4"]`, "layer_height": `"0.2"`, "curr_bed_type": `"Textured PEI Plate"`,
		"enable_prime_tower": `"1"`, "prime_tower_width": `"35"`, "prime_tower_brim_width": `"3"`, "wipe_tower_x": `["165"]`, "wipe_tower_y": `["200"]`,
		"brim_type": `"no_brim"`, "brim_width": `"5"`, "brim_object_gap": `"0.1"`, "enable_support": `"0"`, "raft_layers": `"0"`, "print_sequence": `"by layer"`,
	}
	for k, v := range settings {
		project[k] = v
	}
	keys := make([]string, 0, len(project))
	for k := range project {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var cfg strings.Builder
	cfg.WriteString("{\n")
	for i, k := range keys {
		key, _ := json.Marshal(k)
		fmt.Fprintf(&cfg, "    %s: %s", key, project[k])
		if i+1 < len(keys) {
			cfg.WriteString(",")
		}
		cfg.WriteString("\n")
	}
	cfg.WriteString("}")
	members["Metadata/project_settings.config"] = cfg.String()
	members["[Content_Types].xml"] = strings.Replace(ContentTypes, `<Override PartName="/Metadata/plate_1.gcode" ContentType="text/x.gcode"/>`, "", 1)
	members["_rels/.rels"] = RootRels
	members["3D/_rels/3dmodel.model.rels"] = `<?xml version="1.0" encoding="UTF-8"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` + rels.String() + `</Relationships>`
	members["Metadata/plate_1.png"] = "\x89PNG-stale-preview"
	return members
}
