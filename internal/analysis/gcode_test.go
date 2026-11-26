package analysis
import("context";"testing";"bytes";"image/png")
func TestLayerPaths(t *testing.T){
 g:=[]byte("G90\nM83\nG1 X0 Y0 Z0.2\n; CHANGE_LAYER\n; Z_HEIGHT: 0.2\n; FEATURE: Outer wall\nG1 X10 E1\n; FEATURE: Support\nG1 Y5 E1\nG1 X0\n; CHANGE_LAYER\n; Z_HEIGHT: 0.4\nM82\nG92 E0\n; FEATURE: Inner wall\nG1 X5 E1\nG2 X6 Y6 E2\n")
 r,s,e:=ParseLayers(context.Background(),g,1);if e!=nil{t.Fatal(e)}
 if r.Layers[0].Tools["0"]!=2 {t.Fatal("wrong tool count")}
 if len(r.Layers)!=2||r.Layers[0].ModelMM!=10||r.Layers[0].SupportMM!=5||r.Layers[0].TravelMM!=10||r.Layers[1].ModelMM!=5||r.UnsupportedArcs!=1{t.Fatalf("unexpected %+v",r)}
 b,e:=RenderLayer(s,false);if e!=nil{t.Fatal(e)};cfg,e:=png.DecodeConfig(bytes.NewReader(b));if e!=nil||cfg.Width!=768{t.Fatal("invalid preview")}
}
func TestNoLayers(t *testing.T){if _,_,e:=ParseLayers(context.Background(),[]byte("G1 X10"),0);e==nil{t.Fatal("missing markers accepted")}}
