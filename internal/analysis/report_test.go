package analysis
import("archive/zip";"bytes";"testing")
func TestParse(t *testing.T){
 var b bytes.Buffer;z:=zip.NewWriter(&b);w,e:=z.Create("Metadata/slice_info.config");if e!=nil{t.Fatal(e)}
 _,e=w.Write([]byte(`<config><header><header_item key="X-BBL-Client-Version" value="02.09.01.70"/></header><plate><metadata key="index" value="1"/><metadata key="prediction" value="18786"/><metadata key="weight" value="64.86"/><metadata key="first_layer_time" value="-28.48"/><warning msg="not_support_traditional_timelapse" level="2" error_code="10018003"/></plate></config>`));if e!=nil{t.Fatal(e)};if e=z.Close();e!=nil{t.Fatal(e)}
 r,e:=Parse(b.Bytes());if e!=nil{t.Fatal(e)};if r.Seconds!=18786||r.Grams!=64.86||r.Plates[0].FirstLayerSeconds!=nil||r.Plates[0].Warnings[0].Code!="10018003"{t.Fatalf("unexpected report: %+v",r)}
}
func TestInvalidZIP(t *testing.T){if _,e:=Parse([]byte("invalid"));e==nil{t.Fatal("expected error")}}
