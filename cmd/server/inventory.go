package main

import (
 "context"
 "fmt"
 "math"
 "regexp"
 "strings"
 "sync"

 "github.com/modelcontextprotocol/go-sdk/mcp"
 "github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

const spoolPath = "/inventory/spools"

type inventoryClient interface {
 JSON(context.Context,string,string,any)(any,error)
}
type SpoolID struct { ID int `json:"id" jsonschema:"positive inventory spool ID"` }
type SpoolList struct { IncludeArchived bool `json:"include_archived,omitempty"` }
type SpoolSearch struct {
 Brand string `json:"brand,omitempty"`
 Material string `json:"material,omitempty"`
 Color string `json:"color,omitempty"`
 Subtype string `json:"subtype,omitempty"`
 IncludeArchived bool `json:"include_archived,omitempty"`
}
type SpoolFields struct {
 Brand string `json:"brand,omitempty"`
 Material string `json:"material,omitempty"`
 Subtype string `json:"subtype,omitempty"`
 ColorName string `json:"color_name,omitempty"`
 RGBA string `json:"rgba,omitempty" jsonschema:"eight hex digits RRGGBBAA without hash"`
 Note string `json:"note,omitempty"`
 StorageLocation string `json:"storage_location,omitempty"`
 MaterialNumber string `json:"material_number,omitempty"`
 SlicerFilament string `json:"slicer_filament,omitempty"`
 SlicerFilamentName string `json:"slicer_filament_name,omitempty"`
 CostPerKg *float64 `json:"cost_per_kg,omitempty"`
}
type SpoolCreateInput struct {
 SpoolFields
 LabelWeight int `json:"label_weight" jsonschema:"original net filament weight in grams"`
 CoreWeight *int `json:"core_weight,omitempty" jsonschema:"total empty spool including cardboard in grams; required unless a supported tare reference is selected"`
 TareReference string `json:"tare_reference,omitempty" jsonschema:"optional bambu-petg, sunlu-gen3 or elegoo-petg-pro; estimated references"`
 GrossWeight *float64 `json:"gross_weight,omitempty" jsonschema:"measured gross grams; omit if using remaining_weight"`
 RemainingWeight *float64 `json:"remaining_weight,omitempty" jsonschema:"net grams; provide exactly one weight"`
 AllowDuplicate bool `json:"allow_duplicate,omitempty" jsonschema:"true only when user explicitly wants another physical spool matching existing inventory"`
}
type SpoolUpdateInput struct {
 ID int `json:"id"`
 SpoolFields
 CoreWeight *int `json:"core_weight,omitempty"`
}
type SpoolWeightInput struct {
 ID int `json:"id"`
 GrossWeight *float64 `json:"gross_weight,omitempty"`
 RemainingWeight *float64 `json:"remaining_weight,omitempty"`
 CoreWeight *int `json:"core_weight,omitempty" jsonschema:"optional corrected total tare in grams"`
}
var rgbaPattern = regexp.MustCompile("^[0-9a-fA-F]{8}$")
func fieldsPayload(f SpoolFields)(map[string]any,error) {
 p:=map[string]any{}
 for k,v:=range map[string]string{"brand":f.Brand,"material":f.Material,"subtype":f.Subtype,"color_name":f.ColorName,"rgba":f.RGBA,"note":f.Note,"storage_location":f.StorageLocation,"material_number":f.MaterialNumber,"slicer_filament":f.SlicerFilament,"slicer_filament_name":f.SlicerFilamentName} {
  if v=strings.TrimSpace(v);v!="" {p[k]=v}
 }
 if f.RGBA!=""&&!rgbaPattern.MatchString(f.RGBA){return nil,fmt.Errorf("rgba must be eight hex digits")}
 if len(f.Material)>50||len(f.StorageLocation)>255||len(f.MaterialNumber)>64{return nil,fmt.Errorf("field too long")}
 if f.CostPerKg!=nil {if !finite(*f.CostPerKg)||*f.CostPerKg<0{return nil,fmt.Errorf("invalid cost")};p["cost_per_kg"]=*f.CostPerKg}
 return p,nil
}
func finite(v float64)bool{return !math.IsNaN(v)&&!math.IsInf(v,0)}
func usage(label,tare float64,gross,remaining *float64)(float64,error){
 if !finite(label)||!finite(tare)||label<=0||tare<0||(gross==nil)==(remaining==nil){return 0,fmt.Errorf("positive label weight, nonnegative tare and exactly one measured weight required")}
 var net float64
 if gross!=nil {net=*gross-tare}else{net=*remaining}
 if !finite(net)||net<0||net>label{return 0,fmt.Errorf("net weight outside 0..label weight; verify scale and tare")}
 return label-net,nil
}
func tareFor(in SpoolCreateInput)(int,error){
 if in.CoreWeight!=nil {if *in.CoreWeight<0{return 0,fmt.Errorf("negative tare")};return *in.CoreWeight,nil}
 switch in.TareReference {case "bambu-petg":return 251,nil;case "sunlu-gen3":return 220,nil;case "elegoo-petg-pro":return 148,nil}
 return 0,fmt.Errorf("provide core_weight or a supported tare_reference")
}
func listInventory(ctx context.Context,c inventoryClient,archived bool)([]any,error){
 v,e:=c.JSON(ctx,"GET",fmt.Sprintf("%s?include_archived=%t",spoolPath,archived),nil);if e!=nil{return nil,e}
 rows,ok:=v.([]any);if !ok{return nil,fmt.Errorf("unexpected spool list response")};return rows,nil
}
func fieldMatches(row map[string]any,key,value string)bool{
 if strings.TrimSpace(value)==""{return true}
 s,_:=row[key].(string);return strings.EqualFold(strings.TrimSpace(s),strings.TrimSpace(value))
}
func searchInventory(ctx context.Context,c inventoryClient,in SpoolSearch)([]any,error){
 rows,e:=listInventory(ctx,c,in.IncludeArchived);if e!=nil{return nil,e};out:=[]any{}
 for _,v:=range rows {r,ok:=v.(map[string]any);if !ok{return nil,fmt.Errorf("invalid spool record")};if fieldMatches(r,"brand",in.Brand)&&fieldMatches(r,"material",in.Material)&&fieldMatches(r,"color_name",in.Color)&&fieldMatches(r,"subtype",in.Subtype){out=append(out,r)}}
 return out,nil
}
func spoolURL(id int)(string,error){if id<1{return "",fmt.Errorf("invalid spool ID")};return fmt.Sprintf("%s/%d",spoolPath,id),nil}
func createInventory(ctx context.Context,c inventoryClient,in SpoolCreateInput)(any,error){
 if strings.TrimSpace(in.Brand)==""||strings.TrimSpace(in.Material)==""||strings.TrimSpace(in.ColorName)==""{return nil,fmt.Errorf("brand, material and color_name required")}
 p,e:=fieldsPayload(in.SpoolFields);if e!=nil{return nil,e}
 tare,e:=tareFor(in);if e!=nil{return nil,e}
 used,e:=usage(float64(in.LabelWeight),float64(tare),in.GrossWeight,in.RemainingWeight);if e!=nil{return nil,e}
 matches,e:=searchInventory(ctx,c,SpoolSearch{Brand:in.Brand,Material:in.Material,Color:in.ColorName,IncludeArchived:true});if e!=nil{return nil,e}
 if len(matches)>0&&!in.AllowDuplicate{return map[string]any{"created":false,"reason":"matching spools exist; inspect IDs and obtain explicit permission before creating another physical spool","matches":matches},nil}
 p["label_weight"]=in.LabelWeight;p["core_weight"]=tare;p["weight_used"]=used
 return c.JSON(ctx,"POST",spoolPath,p)
}
func updateInventoryWeight(ctx context.Context,c inventoryClient,in SpoolWeightInput)(any,error){
 path,e:=spoolURL(in.ID);if e!=nil{return nil,e}
 v,e:=c.JSON(ctx,"GET",path,nil);if e!=nil{return nil,e}
 r,ok:=v.(map[string]any);if !ok{return nil,fmt.Errorf("invalid spool response")}
 if r["archived_at"]!=nil{return nil,fmt.Errorf("archived spool")}
 if locked,_:=r["weight_locked"].(bool);locked{return nil,fmt.Errorf("spool weight is locked")}
 label,lok:=r["label_weight"].(float64);tare,tok:=r["core_weight"].(float64)
 if in.CoreWeight!=nil {tare=float64(*in.CoreWeight);tok=true}
 if !lok||!tok{return nil,fmt.Errorf("missing spool weights")}
 used,e:=usage(label,tare,in.GrossWeight,in.RemainingWeight);if e!=nil{return nil,e}
 p:=map[string]any{"weight_used":used};if in.CoreWeight!=nil{p["core_weight"]=*in.CoreWeight}
 return c.JSON(ctx,"PATCH",path,p)
}
func registerInventory(s *mcp.Server,c *bambuddy.Client){
 var writes sync.Mutex
 mcp.AddTool(s,&mcp.Tool{Name:"list_spools",Description:"List native BamBuddy inventory spools; archived excluded by default"},func(ctx context.Context,_ *mcp.CallToolRequest,in SpoolList)(*mcp.CallToolResult,Output,error){v,e:=listInventory(ctx,c,in.IncludeArchived);return nil,Output{v},e})
 mcp.AddTool(s,&mcp.Tool{Name:"get_spool",Description:"Read one native inventory spool by ID"},func(ctx context.Context,_ *mcp.CallToolRequest,in SpoolID)(*mcp.CallToolResult,Output,error){p,e:=spoolURL(in.ID);if e!=nil{return nil,Output{},e};v,e:=c.JSON(ctx,"GET",p,nil);return nil,Output{v},e})
 mcp.AddTool(s,&mcp.Tool{Name:"search_spools",Description:"Find native inventory spools by exact case-insensitive brand, material, color and subtype; empty filters ignored"},func(ctx context.Context,_ *mcp.CallToolRequest,in SpoolSearch)(*mcp.CallToolResult,Output,error){v,e:=searchInventory(ctx,c,in);return nil,Output{v},e})
 mcp.AddTool(s,&mcp.Tool{Name:"create_spool",Description:"Create a physical spool only on user request. Existing matching spools prevent creation unless allow_duplicate explicitly authorized. All weights in grams."},func(ctx context.Context,_ *mcp.CallToolRequest,in SpoolCreateInput)(*mcp.CallToolResult,Output,error){writes.Lock();defer writes.Unlock();v,e:=createInventory(ctx,c,in);return nil,Output{v},e})
 mcp.AddTool(s,&mcp.Tool{Name:"update_spool",Description:"Patch specified nonempty metadata for an explicitly identified spool; use update_spool_weight for net weight corrections"},func(ctx context.Context,_ *mcp.CallToolRequest,in SpoolUpdateInput)(*mcp.CallToolResult,Output,error){writes.Lock();defer writes.Unlock();path,e:=spoolURL(in.ID);if e!=nil{return nil,Output{},e};p,e:=fieldsPayload(in.SpoolFields);if e!=nil{return nil,Output{},e};if in.CoreWeight!=nil{if *in.CoreWeight<0{return nil,Output{},fmt.Errorf("negative tare")};p["core_weight"]=*in.CoreWeight};if len(p)==0{return nil,Output{},fmt.Errorf("no changes provided")};v,e:=c.JSON(ctx,"PATCH",path,p);return nil,Output{v},e})
 mcp.AddTool(s,&mcp.Tool{Name:"update_spool_weight",Description:"Set absolute remaining filament from gross or net measured grams on an explicit spool ID. Does not reset usage baseline."},func(ctx context.Context,_ *mcp.CallToolRequest,in SpoolWeightInput)(*mcp.CallToolResult,Output,error){writes.Lock();defer writes.Unlock();v,e:=updateInventoryWeight(ctx,c,in);return nil,Output{v},e})
 mcp.AddTool(s,&mcp.Tool{Name:"list_filament_profiles",Description:"List filament slicer presets by source tier, not printer or process presets"},func(ctx context.Context,_ *mcp.CallToolRequest,_ Empty)(*mcp.CallToolResult,Output,error){v,e:=c.JSON(ctx,"GET","/slicer/presets",nil);if e!=nil{return nil,Output{},e};r,ok:=v.(map[string]any);if !ok{return nil,Output{},fmt.Errorf("invalid presets response")};out:=map[string]any{};for _,k:=range []string{"local","standard","cloud","orca_cloud"}{if tier,ok:=r[k].(map[string]any);ok{out[k]=tier["filament"]}};for _,k:=range []string{"cloud_status","orca_cloud_status","stock_aliases"}{if x,ok:=r[k];ok{out[k]=x}};return nil,Output{out},nil})
}
