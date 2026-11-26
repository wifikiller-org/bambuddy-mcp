package main
import(
 "context"
 "encoding/base64"
 "fmt"
 "github.com/modelcontextprotocol/go-sdk/mcp"
 "github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
 "github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)
type GcodeInput struct{ID int `json:"id"`;Plate int `json:"plate"`;Layer int `json:"layer,omitempty"`;Travel bool `json:"travel,omitempty"`}
type LayerImage struct{PreviewData; Stats analysis.LayerStat `json:"stats"`;UnsupportedArcs int `json:"unsupported_arc_moves_on_plate"`;Legend map[string]string `json:"legend"`}
func registerGcode(s *mcp.Server,c *bambuddy.Client){
 mcp.AddTool(s,&mcp.Tool{Name:"get_layer_statistics",Description:"Analyze Bambu G-code layer markers and XY paths including supported I/J arcs on one sliced plate. Returns one-based layers and path lengths by feature; not a print safety validation."},func(ctx context.Context,_ *mcp.CallToolRequest,in GcodeInput)(*mcp.CallToolResult,analysis.LayerReport,error){
  b,e:=c.Download(ctx,in.ID);if e!=nil{return nil,analysis.LayerReport{},e};g,e:=analysis.PlateGcode(b,in.Plate);if e!=nil{return nil,analysis.LayerReport{},e};r,_,e:=analysis.ParseLayers(ctx,g,0);return nil,r,e
 })
 mcp.AddTool(s,&mcp.Tool{Name:"get_layer_preview",Description:"Render one-based Bambu G-code layer as a cropped XY centerline PNG with model, support, other and optional travel paths. Supported XY I/J arcs are rendered; unsupported arcs are counted and omitted."},func(ctx context.Context,_ *mcp.CallToolRequest,in GcodeInput)(*mcp.CallToolResult,LayerImage,error){
  if in.Layer<1{return nil,LayerImage{},fmt.Errorf("positive layer required")}
  b,e:=c.Download(ctx,in.ID);if e!=nil{return nil,LayerImage{},e};g,e:=analysis.PlateGcode(b,in.Plate);if e!=nil{return nil,LayerImage{},e};r,p,e:=analysis.ParseLayers(ctx,g,in.Layer);if e!=nil{return nil,LayerImage{},e};img,e:=analysis.RenderLayer(p,in.Travel);if e!=nil{return nil,LayerImage{},e};if len(img)>512<<10{return nil,LayerImage{},fmt.Errorf("rendered image exceeds limit")}
  v:=LayerImage{PreviewData:PreviewData{"image/png",base64.StdEncoding.EncodeToString(img),768,768},Stats:r.Layers[in.Layer-1],UnsupportedArcs:r.UnsupportedArcs,Legend:map[string]string{"blue":"model","green":"support","orange":"other","gray":"travel"}}
  return &mcp.CallToolResult{Content:[]mcp.Content{&mcp.ImageContent{Data:img,MIMEType:"image/png"}}},v,nil
 })
}
