package analysis

import (
 "bufio"
 "bytes"
 "context"
 "fmt"
 "image"
 "image/color"
 "image/png"
 "math"
 "strconv"
 "strings"
)

type LayerStat struct {
 Index int `json:"index"`
 Z float64 `json:"z_mm"`
 ModelMM float64 `json:"model_path_mm"`
 ToolPathMM map[string]float64 `json:"extrusion_path_mm_by_tool"`
 SupportMM float64 `json:"support_path_mm"`
 OtherMM float64 `json:"other_path_mm"`
 TravelMM float64 `json:"travel_mm"`
 ExtrusionMoves int `json:"extrusion_moves"`
 Tools map[string]int `json:"extrusion_moves_by_tool"`
}
type LayerReport struct {
 Layers []LayerStat `json:"layers"`
 RenderedArcs int `json:"supported_arc_moves"`
 UnsupportedArcs int `json:"unsupported_arc_moves"`
 SupportLayers int `json:"support_layers"`
 SupportTotalMM float64 `json:"support_total_mm"`
 Notes []string `json:"notes"`
}
type segment struct { x,y,u,v float64; kind string; tool int; speed float64 }

func PlateGcode(data []byte,plate int)([]byte,error){
 if plate<1||plate>256{return nil,fmt.Errorf("invalid plate index")}
 return Member(data,fmt.Sprintf("Metadata/plate_%d.gcode",plate),96<<20)
}
func number(s string)(float64,bool){
 v,e:=strconv.ParseFloat(s,64);return v,e==nil&&!math.IsNaN(v)&&!math.IsInf(v,0)&&math.Abs(v)<1e8
}
func ParseLayers(ctx context.Context,data []byte,selected int)(LayerReport,[]segment,error){
 out:=LayerReport{Notes:[]string{"One-based layers from Bambu layer-change comments; startup before first marker excluded.","XY centerline lengths, not filament usage or extrusion width. Travel includes XY moves without positive extrusion.","G17 XY arcs with relative I/J centers are included; unsupported arcs are counted and omitted. Arc previews use short chords. Unknown features may be classified as model."}}
 var segs []segment
 var x,y,z,e,feed float64
 var haveX,haveY bool
 absXYZ,absE:=true,true
 plane:=17
 relativeCenter:=true
 tool:=0
 feature:=""
 layer:=0
 scanner:=bufio.NewScanner(bytes.NewReader(data));scanner.Buffer(make([]byte,64<<10),1<<20)
 lines:=0
 for scanner.Scan(){
  lines++;if lines%4096==0{if err:=ctx.Err();err!=nil{return out,nil,err}}
  raw:=strings.TrimSpace(scanner.Text())
  cmd,comment,_:=strings.Cut(raw,";")
  comment=strings.TrimSpace(comment)
  if comment=="CHANGE_LAYER"||comment=="LAYER_CHANGE" {
   if len(out.Layers)>=10000{return out,nil,fmt.Errorf("layer limit exceeded")}
   layer++;feature=""
   out.Layers=append(out.Layers,LayerStat{Index:layer,Z:z,Tools:map[string]int{},ToolPathMM:map[string]float64{}})
  }
  if layer>0&&strings.HasPrefix(comment,"Z_HEIGHT:"){if v,ok:=number(strings.TrimSpace(strings.TrimPrefix(comment,"Z_HEIGHT:")));ok{out.Layers[layer-1].Z=v}}
  if layer>0&&strings.HasPrefix(comment,"Z:"){if v,ok:=number(strings.TrimSpace(strings.TrimPrefix(comment,"Z:")));ok{out.Layers[layer-1].Z=v}}
  if strings.HasPrefix(comment,"FEATURE:"){feature=strings.ToLower(strings.TrimSpace(strings.TrimPrefix(comment,"FEATURE:")))}
  if strings.HasPrefix(comment,"TYPE:"){feature=strings.ToLower(strings.TrimSpace(strings.TrimPrefix(comment,"TYPE:")))}
  fields:=strings.Fields(cmd);if len(fields)==0{continue}
  op:=strings.ToUpper(fields[0])
  if op=="G17"{plane=17;continue};if op=="G18"{plane=18;continue};if op=="G19"{plane=19;continue}
  if op=="G90.1"{relativeCenter=false;continue};if op=="G91.1"{relativeCenter=true;continue}
  if op=="G90"{absXYZ=true;continue};if op=="G91"{absXYZ=false;continue}
  if op=="M82"{absE=true;continue};if op=="M83"{absE=false;continue}
  if strings.HasPrefix(op,"T"){if v,err:=strconv.Atoi(op[1:]);err==nil&&v>=0&&v<32{tool=v};continue}
  if op!="G0"&&op!="G1"&&op!="G2"&&op!="G3"&&op!="G92"{continue}
  nx,ny,nz,ne:=x,y,z,e;hx,hy:=haveX,haveY
  var i,j float64;hasCenter:=false;hasR:=false
  for _,f:=range fields[1:]{
   if len(f)<2{continue};v,ok:=number(f[1:]);if !ok{continue}
   switch f[0]{case 'F':if v>0&&op!="G92"{feed=v}
   case 'I':i=v;hasCenter=true
   case 'J':j=v;hasCenter=true
   case 'R':hasR=true
   case 'X':if absXYZ||op=="G92"{nx=v;hx=true}else{nx+=v}
   case 'Y':if absXYZ||op=="G92"{ny=v;hy=true}else{ny+=v}
   case 'Z':if absXYZ||op=="G92"{nz=v}else{nz+=v}
   case 'E':if absE||op=="G92"{ne=v}else{ne+=v}}
  }
  isArc:=op=="G2"||op=="G3"
  var arc xyArc
  arcOK:=false
  if layer>0&&isArc {
   if plane==17&&relativeCenter&&hasCenter&&!hasR&&haveX&&haveY&&hx&&hy {arc,arcOK=makeXYArc(x,y,nx,ny,i,j,op=="G2")}
   if arcOK{out.RenderedArcs++}else{out.UnsupportedArcs++}
  }
  if layer>0&&(op=="G0"||op=="G1"||arcOK)&&haveX&&haveY&&hx&&hy{
   dist:=math.Hypot(nx-x,ny-y)
   if arcOK{dist=arc.r*math.Abs(arc.sweep)}
   if dist>1e-6 {
    st:=&out.Layers[layer-1];kind:="travel"
    if ne-e>1e-7 {
     st.ExtrusionMoves++;st.Tools[strconv.Itoa(tool)]++;st.ToolPathMM[strconv.Itoa(tool)]+=dist
     switch {case strings.Contains(feature,"support"):kind="support";st.SupportMM+=dist
     case feature==""||strings.Contains(feature,"prime")||strings.Contains(feature,"wipe")||strings.Contains(feature,"skirt")||strings.Contains(feature,"brim")||strings.Contains(feature,"purge")||strings.Contains(feature,"custom"):kind="other";st.OtherMM+=dist
     default:kind="model";st.ModelMM+=dist}
    }else{st.TravelMM+=dist}
    if selected==layer{
     count:=1
     if arcOK{count=int(math.Ceil(math.Max(math.Abs(arc.sweep)/(math.Pi/36),dist/0.25)))}
     if count>250000-len(segs){return out,nil,fmt.Errorf("selected layer segment limit exceeded")}
     px,py:=x,y
     for k:=1;k<=count;k++{
      qx,qy:=nx,ny
      if arcOK&&k<count{angle:=arc.start+arc.sweep*float64(k)/float64(count);qx=arc.cx+arc.r*math.Cos(angle);qy=arc.cy+arc.r*math.Sin(angle)}
      segs=append(segs,segment{px,py,qx,qy,kind,tool,feed/60});px,py=qx,qy
     }
    }
   }
  }
  x,y,z,e,haveX,haveY=nx,ny,nz,ne,hx,hy
 }
 if err:=scanner.Err();err!=nil{return out,nil,err}
 if len(out.Layers)==0{return out,nil,fmt.Errorf("no supported Bambu layer-change markers")}
 if selected>len(out.Layers){return out,nil,fmt.Errorf("layer index out of range")}
 for _,st:=range out.Layers{out.SupportTotalMM+=st.SupportMM;if st.SupportMM>0{out.SupportLayers++}}
 return out,segs,nil
}

// xyArc interprets relative I/J center offsets in the XY plane.
type xyArc struct { cx,cy,r,start,sweep float64 }
func makeXYArc(x,y,nx,ny,i,j float64,clockwise bool)(xyArc,bool){
 a:=xyArc{cx:x+i,cy:y+j,r:math.Hypot(i,j)}
 if a.r<1e-7 || a.r>1e6 {return a,false}
 endR:=math.Hypot(nx-a.cx,ny-a.cy)
 if math.Abs(endR-a.r)>math.Max(0.02,a.r*0.001){return a,false}
 a.start=math.Atan2(y-a.cy,x-a.cx)
 end:=math.Atan2(ny-a.cy,nx-a.cx)
 a.sweep=end-a.start
 if clockwise {for a.sweep>=0 {a.sweep-=2*math.Pi}} else {for a.sweep<=0 {a.sweep+=2*math.Pi}}
 return a,true
}

func RenderLayer(segs []segment,travel bool)([]byte,error){
 b,_,err:=RenderLayerWithOptions(segs,RenderOptions{Travel:travel});return b,err
}
type Bounds struct {
 MinX float64 `json:"min_x"`
 MinY float64 `json:"min_y"`
 MaxX float64 `json:"max_x"`
 MaxY float64 `json:"max_y"`
}
type RenderOptions struct {
 Travel bool
 Mode string
 View *Bounds
 ToolColors map[string]string
}
func validBounds(v Bounds)bool{
 for _,n:=range []float64{v.MinX,v.MinY,v.MaxX,v.MaxY}{if math.IsNaN(n)||math.IsInf(n,0)||math.Abs(n)>10000{return false}}
 return v.MaxX-v.MinX>=0.1&&v.MaxY-v.MinY>=0.1
}
// Clip to the requested rectangle before pixel conversion, bounding rendering work.
func clipSegment(s segment,b Bounds)(segment,bool){
 dx,dy:=s.u-s.x,s.v-s.y;t0,t1:=0.0,1.0
 for _,pq:=range [][2]float64{{-dx,s.x-b.MinX},{dx,b.MaxX-s.x},{-dy,s.y-b.MinY},{dy,b.MaxY-s.y}}{
 p,q:=pq[0],pq[1];if p==0{if q<0{return s,false};continue};r:=q/p
 if p<0{if r>t1{return s,false};t0=math.Max(t0,r)}else{if r<t0{return s,false};t1=math.Min(t1,r)}
 }
 s.u,s.v=s.x+dx*t1,s.y+dy*t1;s.x,s.y=s.x+dx*t0,s.y+dy*t0
 return s,true
}
func parseColor(s string)(color.RGBA,bool){
 if len(s)!=7||s[0]!='#'{return color.RGBA{},false};n,e:=strconv.ParseUint(s[1:],16,24);return color.RGBA{uint8(n>>16),uint8(n>>8),uint8(n),255},e==nil
}
func RenderLayerWithOptions(segs []segment,opt RenderOptions)([]byte,Bounds,error){
 const size=768
 b:=Bounds{math.Inf(1),math.Inf(1),math.Inf(-1),math.Inf(-1)}
 if opt.Mode==""{opt.Mode="feature"}
 if opt.Mode!="feature"&&opt.Mode!="filament"&&opt.Mode!="speed"{return nil,b,fmt.Errorf("invalid color mode")}
 if opt.View!=nil{b=*opt.View;if !validBounds(b){return nil,b,fmt.Errorf("invalid viewport")}}else{
 for _,s:=range segs{if s.kind=="travel"&&!opt.Travel{continue};b.MinX=math.Min(b.MinX,math.Min(s.x,s.u));b.MinY=math.Min(b.MinY,math.Min(s.y,s.v));b.MaxX=math.Max(b.MaxX,math.Max(s.x,s.u));b.MaxY=math.Max(b.MaxY,math.Max(s.y,s.v))}
 if math.IsInf(b.MinX,0){return nil,b,fmt.Errorf("no visible paths for layer")}
 if b.MaxX-b.MinX<1{b.MaxX=b.MinX+1};if b.MaxY-b.MinY<1{b.MaxY=b.MinY+1}
 }
 im:=image.NewRGBA(image.Rect(0,0,size,size));bg:=color.RGBA{249,250,252,255}
 for y:=0;y<size;y++{for x:=0;x<size;x++{im.SetRGBA(x,y,bg)}}
 scale:=float64(size-48)/math.Max(b.MaxX-b.MinX,b.MaxY-b.MinY)
 point:=func(x,y float64)(int,int){return int(math.Round(float64(size)/2+(x-(b.MinX+b.MaxX)/2)*scale)),int(math.Round(float64(size)/2-(y-(b.MinY+b.MaxY)/2)*scale))}
 colors:=map[string]color.RGBA{"model":{35,95,175,255},"support":{20,150,90,255},"other":{220,135,30,255},"travel":{185,190,200,255}}
 for _,kind:=range []string{"travel","other","support","model"}{
 if kind=="travel"&&!opt.Travel{continue}
 for _,s:=range segs{
 if s.kind!=kind{continue};s,ok:=clipSegment(s,b);if !ok{continue}
 c:=colors[kind]
 if kind!="travel"&&opt.Mode=="filament"{c=color.RGBA{125,125,125,255};if v,ok:=parseColor(opt.ToolColors[strconv.Itoa(s.tool)]);ok{c=v}}
 if kind!="travel"&&opt.Mode=="speed"{q:=math.Min(1,math.Max(0,s.speed/300));c=color.RGBA{uint8(30+210*q),uint8(100-40*q),uint8(220-190*q),255}}
 x,y:=point(s.x,s.y);u,v:=point(s.u,s.v);dx,dy:=u-x,v-y;n:=int(math.Max(math.Abs(float64(dx)),math.Abs(float64(dy))))
 if n==0{im.SetRGBA(x,y,c);continue};for j:=0;j<=n;j++{im.SetRGBA(x+dx*j/n,y+dy*j/n,c)}
 }
 }
 var buf bytes.Buffer;if err:=png.Encode(&buf,im);err!=nil{return nil,b,err};return buf.Bytes(),b,nil
}
