// Package testfixtures builds synthetic, anonymised Bambu Studio 3MF
// packages for tests.
package testfixtures

import (
	"archive/zip"
	"bytes"
	"sort"
	"strconv"
	"strings"
)

const ContentTypes = `<?xml version="1.0" encoding="UTF-8"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="model" ContentType="application/vnd.ms-package.3dmanufacturing-3dmodel+xml"/><Default Extension="png" ContentType="image/png"/><Default Extension="gcode" ContentType="text/x.gcode"/><Override PartName="/Metadata/plate_1.gcode" ContentType="text/x.gcode"/></Types>`

const RootRels = `<?xml version="1.0" encoding="UTF-8"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Target="/3D/3dmodel.model" Id="rel-1" Type="http://schemas.microsoft.com/3dmanufacturing/2013/01/3dmodel"/><Relationship Target="/Metadata/plate_1.png" Id="rel-2" Type="http://schemas.openxmlformats.org/package/2006/relationships/metadata/thumbnail"/></Relationships>`

const ModelRels = `<?xml version="1.0" encoding="UTF-8"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Target="/3D/Objects/object_1.model" Id="rel-1" Type="http://schemas.microsoft.com/3dmanufacturing/2013/01/3dmodel"/><Relationship Target="/3D/Objects/object_2.model" Id="rel-2" Type="http://schemas.microsoft.com/3dmanufacturing/2013/01/3dmodel"/><Relationship Target="/3D/Objects/object_3.model" Id="rel-3" Type="http://schemas.microsoft.com/3dmanufacturing/2013/01/3dmodel"/></Relationships>`

const GcodeRels = `<?xml version="1.0" encoding="UTF-8"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Target="/Metadata/plate_1.gcode" Id="rel-1" Type="http://schemas.bambulab.com/package/2021/gcode"/><Relationship Target="/Metadata/plate_2.gcode" Id="rel-2" Type="http://schemas.bambulab.com/package/2021/gcode"/></Relationships>`

// UseUniqueMeshIDs makes the fixture compatible with Bambu's cross-member mesh cache.
func UseUniqueMeshIDs(m map[string]string) {
	const root, settings = "3D/3dmodel.model", "Metadata/model_settings.config"
	for file, ids := range map[string][]int{"object_1": {11}, "object_2": {21, 22}, "object_3": {31}} {
		member := "3D/Objects/" + file + ".model"
		for i, id := range ids {
			old, next := strconv.Itoa(i+1), strconv.Itoa(id)
			m[member] = strings.ReplaceAll(m[member], `<object id="`+old+`"`, `<object id="`+next+`"`)
			m[root] = strings.ReplaceAll(m[root], `p:path="/`+member+`" objectid="`+old+`"`, `p:path="/`+member+`" objectid="`+next+`"`)
		}
	}
	m[settings] = strings.NewReplacer(
		`<part id="1" subtype="normal_part"><metadata key="name" value="Laptop`, `<part id="11" subtype="normal_part"><metadata key="name" value="Laptop`,
		`<part id="1" subtype="normal_part"><metadata key="name" value="Waterbottle`, `<part id="21" subtype="normal_part"><metadata key="name" value="Waterbottle`,
		`<part id="2" subtype="modifier_part"`, `<part id="22" subtype="modifier_part"`,
		`<part id="1" subtype="normal_part"><metadata key="name" value="Cable`, `<part id="31" subtype="normal_part"><metadata key="name" value="Cable`,
	).Replace(m[settings])
}

// Root objects 2 (stand), 4 (holder, two instances, normal part and
// modifier) and 6 (clip). Plate 1 holds 2/0 and 4/0, plate 2 holds 4/1 and
// 6/0. Plate 2 starts at X=307.2 mm for a 256 mm bed with two plates.
const RootModel = `<?xml version="1.0" encoding="UTF-8"?>
<model unit="millimeter" xml:lang="en-US" xmlns="http://schemas.microsoft.com/3dmanufacturing/core/2015/02" xmlns:BambuStudio="http://schemas.bambulab.com/package/2021" xmlns:p="http://schemas.microsoft.com/3dmanufacturing/production/2015/06" requiredextensions="p">
 <metadata name="Application">BambuStudio-02.08.02.61</metadata>
 <metadata name="BambuStudio:3mfVersion">1</metadata>
 <resources>
  <object id="2" p:UUID="00000001-61cb-4c03-9d28-80fed5dfa1dc" type="model"><components><component p:path="/3D/Objects/object_1.model" objectid="1" p:UUID="00010000-b206-40ff-9872-83e8017abed1" transform="1 0 0 0 1 0 0 0 1 0 0 0"/></components></object>
  <object id="4" p:UUID="00000002-61cb-4c03-9d28-80fed5dfa1dc" type="model"><components><component p:path="/3D/Objects/object_2.model" objectid="1" p:UUID="00020000-b206-40ff-9872-83e8017abed1" transform="1 0 0 0 1 0 0 0 1 0 0 0"/><component p:path="/3D/Objects/object_2.model" objectid="2" p:UUID="00020001-b206-40ff-9872-83e8017abed1" transform="1 0 0 0 1 0 0 0 1 0 0 0"/></components></object>
  <object id="6" p:UUID="00000003-61cb-4c03-9d28-80fed5dfa1dc" type="model"><components><component p:path="/3D/Objects/object_3.model" objectid="1" p:UUID="00030000-b206-40ff-9872-83e8017abed1" transform="1 0 0 0 1 0 0 0 1 0 0 0"/></components></object>
 </resources>
 <build p:UUID="2c7c17d8-22b5-4d84-8835-1976022ea369">
  <item objectid="2" p:UUID="00000002-b1ec-4553-aec9-835e5b724bb4" transform="1 0 0 0 1 0 0 0 1 170 20 0" printable="1"/>
  <item objectid="4" p:UUID="00000004-b1ec-4553-aec9-835e5b724bb4" transform="0 1 0 -1 0 0 0 0 1 150 100 0" printable="1"/>
  <item objectid="4" p:UUID="00000005-b1ec-4553-aec9-835e5b724bb4" transform="1 0 0 0 1 0 0 0 1 357.2 60 0" printable="1"/>
  <item objectid="6" p:UUID="00000006-b1ec-4553-aec9-835e5b724bb4" transform="1 0 0 0 1 0 0 0 1 507.2 200 0" printable="1"/>
 </build>
</model>`

func box(id int, x, y, z float64, paint bool) string {
	attr := ""
	if paint {
		attr = ` paint_supports="4" paint_seam="8"`
	}
	f := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	return `<object id="` + strconv.Itoa(id) + `" type="model"><mesh><vertices>` +
		`<vertex x="0" y="0" z="0"/><vertex x="` + f(x) + `" y="0" z="0"/><vertex x="0" y="` + f(y) + `" z="0"/><vertex x="0" y="0" z="` + f(z) + `"/>` +
		`</vertices><triangles><triangle v1="0" v2="2" v3="1"` + attr + `/><triangle v1="0" v2="1" v3="3"/><triangle v1="0" v2="3" v3="2"/><triangle v1="1" v2="2" v3="3"/></triangles></mesh></object>`
}

func subModel(objects ...string) string {
	out := `<?xml version="1.0" encoding="UTF-8"?>
<model unit="millimeter" xml:lang="en-US" xmlns="http://schemas.microsoft.com/3dmanufacturing/core/2015/02" xmlns:BambuStudio="http://schemas.bambulab.com/package/2021" xmlns:p="http://schemas.microsoft.com/3dmanufacturing/production/2015/06" requiredextensions="p"><resources>`
	for _, o := range objects {
		out += o
	}
	return out + `</resources><build/></model>`
}

const ModelSettings = `<?xml version="1.0" encoding="UTF-8"?>
<config>
  <object id="2">
    <metadata key="name" value="Laptop Stand Base.stl"/>
    <metadata key="extruder" value="1"/>
    <part id="1" subtype="normal_part"><metadata key="name" value="Laptop Stand Base.stl"/><metadata key="matrix" value="1 0 0 0 0 1 0 0 0 0 1 0 0 0 0 1"/><mesh_stat edges_fixed="0" degenerate_facets="0" facets_removed="0" facets_reversed="0" backwards_edges="0"/></part>
  </object>
  <object id="4">
    <metadata key="name" value="Waterbottle Holder.stl"/>
    <metadata key="extruder" value="1"/>
    <metadata key="enable_support" value="1"/>
    <part id="1" subtype="normal_part"><metadata key="name" value="Waterbottle Holder.stl"/><metadata key="wall_loops" value="5"/></part>
    <part id="2" subtype="modifier_part"><metadata key="name" value="Modifier"/><metadata key="sparse_infill_density" value="40%"/></part>
  </object>
  <object id="6">
    <metadata key="name" value="Cable Clip.stl"/>
    <metadata key="extruder" value="1"/>
    <part id="1" subtype="normal_part"><metadata key="name" value="Cable Clip.stl"/></part>
  </object>
  <plate>
    <metadata key="plater_id" value="1"/>
    <metadata key="plater_name" value="Main"/>
    <metadata key="locked" value="false"/>
    <metadata key="gcode_file" value="Metadata/plate_1.gcode"/>
    <metadata key="thumbnail_file" value="Metadata/plate_1.png"/>
    <metadata key="pattern_bbox_file" value="Metadata/plate_1.json"/>
    <model_instance><metadata key="object_id" value="2"/><metadata key="instance_id" value="0"/><metadata key="identify_id" value="101"/></model_instance>
    <model_instance><metadata key="object_id" value="4"/><metadata key="instance_id" value="0"/><metadata key="identify_id" value="102"/></model_instance>
  </plate>
  <plate>
    <metadata key="plater_id" value="2"/>
    <metadata key="plater_name" value="Spare"/>
    <metadata key="locked" value="false"/>
    <metadata key="gcode_file" value="Metadata/plate_2.gcode"/>
    <model_instance><metadata key="object_id" value="4"/><metadata key="instance_id" value="1"/><metadata key="identify_id" value="103"/></model_instance>
    <model_instance><metadata key="object_id" value="6"/><metadata key="instance_id" value="0"/><metadata key="identify_id" value="104"/></model_instance>
  </plate>
  <assemble>
   <assemble_item object_id="2" instance_id="0" transform="1 0 0 0 1 0 0 0 1 170 20 0" offset="0 0 0"/>
   <assemble_item object_id="4" instance_id="0" transform="0 1 0 -1 0 0 0 0 1 150 100 0" offset="0 0 0"/>
   <assemble_item object_id="4" instance_id="1" transform="1 0 0 0 1 0 0 0 1 357.2 60 0" offset="0 0 0"/>
   <assemble_item object_id="6" instance_id="0" transform="1 0 0 0 1 0 0 0 1 507.2 200 0" offset="0 0 0"/>
  </assemble>
</config>`

const ProjectSettings = `{
    "version": "02.08.02.61",
    "printer_settings_id": "Bambu Lab A1 0.4 nozzle",
    "print_settings_id": "0.20mm Standard @BBL A1",
    "filament_settings_id": ["SUNLU PETG @BBL A1"],
    "filament_type": ["PETG"],
    "filament_colour": ["#1E90FF"],
    "nozzle_diameter": ["0.4"],
    "layer_height": "0.2",
    "wall_loops": "5",
    "sparse_infill_density": "20%",
    "sparse_infill_pattern": "grid",
    "enable_support": "1",
    "support_type": "normal(auto)",
    "support_top_z_distance": "0.2",
    "support_interface_top_layers": "2",
    "support_interface_spacing": "0.5",
    "support_interface_speed": ["80"],
    "nozzle_temperature": ["245"],
    "nozzle_temperature_initial_layer": ["250"],
    "textured_plate_temp": ["60"],
    "fan_min_speed": ["10"],
    "fan_max_speed": ["30"],
    "overhang_fan_speed": ["90"],
    "overhang_fan_threshold": ["25%"],
    "filament_max_volumetric_speed": ["9"],
    "filament_flow_ratio": ["0.98"],
    "filament_extruder_variant": ["Direct Drive Standard"],
    "filament_self_index": ["1"],
    "curr_bed_type": "Textured PEI Plate",
    "printable_area": ["0x0", "256x0", "256x256", "0x256"],
    "printable_height": "256",
    "wipe_tower_x": ["15", "20"],
    "wipe_tower_y": ["220", "210"],
    "different_settings_to_system": ["wall_loops;sparse_infill_density", "", ""]
}`

const SliceInfo = `<?xml version="1.0" encoding="UTF-8"?>
<config>
  <header><header_item key="X-BBL-Client-Type" value="slicer"/><header_item key="X-BBL-Client-Version" value="02.08.02.61"/></header>
  <plate>
    <metadata key="index" value="1"/><metadata key="prediction" value="7200"/><metadata key="weight" value="80.5"/>
    <object identify_id="101" name="Laptop Stand Base.stl" skipped="false"/>
    <object identify_id="102" name="Waterbottle Holder.stl" skipped="false"/>
    <filament id="1" type="PETG" color="#1E90FF" used_m="26.7" used_g="80.5"/>
  </plate>
  <plate>
    <metadata key="index" value="2"/><metadata key="prediction" value="3600"/><metadata key="weight" value="30"/>
    <object identify_id="103" name="Waterbottle Holder.stl" skipped="false"/>
    <object identify_id="104" name="Cable Clip.stl" skipped="false"/>
    <filament id="1" type="PETG" color="#1E90FF" used_m="10" used_g="30"/>
  </plate>
</config>`

// SliceOnly lists the members that only a sliced project contains.
var SliceOnly = []string{"Metadata/slice_info.config", "Metadata/plate_1.gcode", "Metadata/plate_1.gcode.md5", "Metadata/plate_2.gcode", "Metadata/plate_2.gcode.md5"}

// SlicedProject returns the members of a sliced two-plate project.
func SlicedProject() map[string]string {
	return map[string]string{
		"[Content_Types].xml":                       ContentTypes,
		"_rels/.rels":                               RootRels,
		"3D/_rels/3dmodel.model.rels":               ModelRels,
		"3D/3dmodel.model":                          RootModel,
		"3D/Objects/object_1.model":                 subModel(box(1, 60, 40, 20, false)),
		"3D/Objects/object_2.model":                 subModel(box(1, 80, 140, 40, true), box(2, 10, 10, 10, false)),
		"3D/Objects/object_3.model":                 subModel(box(1, 20, 10, 5, false)),
		"Metadata/model_settings.config":            ModelSettings,
		"Metadata/project_settings.config":          ProjectSettings,
		"Metadata/_rels/model_settings.config.rels": GcodeRels,
		"Metadata/slice_info.config":                SliceInfo,
		"Metadata/plate_1.gcode":                    "; HEADER_BLOCK_START\n; CONFIG_BLOCK_START\n; sparse_infill_pattern = grid\n; overhang_fan_speed = 90\n; CONFIG_BLOCK_END\nG28\nM104 S250\nM140 S60\n",
		"Metadata/plate_1.gcode.md5":                "0123456789ABCDEF0123456789ABCDEF",
		"Metadata/plate_2.gcode":                    "G28\n",
		"Metadata/plate_2.gcode.md5":                "FEDCBA9876543210FEDCBA9876543210",
		"Metadata/plate_1.png":                      "\x89PNG-preview",
		"Metadata/plate_1.json":                     `{"bbox_objects":[]}`,
		"Metadata/vendor_extension.bin":             "unknown vendor data",
	}
}

// Unsliced returns the members of the same project without slice results.
func Unsliced() map[string]string {
	members := SlicedProject()
	for _, name := range SliceOnly {
		delete(members, name)
	}
	delete(members, "Metadata/_rels/model_settings.config.rels")
	members["Metadata/model_settings.config"] = strings.NewReplacer(
		`<metadata key="gcode_file" value="Metadata/plate_1.gcode"/>`, "",
		`<metadata key="gcode_file" value="Metadata/plate_2.gcode"/>`, "").Replace(ModelSettings)
	members["[Content_Types].xml"] = strings.Replace(ContentTypes, `<Override PartName="/Metadata/plate_1.gcode" ContentType="text/x.gcode"/>`, "", 1)
	return members
}

// Zip writes members in sorted order so archives are deterministic.
func Zip(members map[string]string) []byte {
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	names := make([]string, 0, len(members))
	for name := range members {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		f, err := w.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate})
		if err != nil {
			panic(err)
		}
		if _, err = f.Write([]byte(members[name])); err != nil {
			panic(err)
		}
	}
	if err := w.Close(); err != nil {
		panic(err)
	}
	return b.Bytes()
}
