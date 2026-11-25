package main

import (
 "context"
 "crypto/subtle"
 "encoding/json"
 "fmt"
 "log"
 "net/http"
 "net/url"
 "os"
 "io"
 "time"

 "github.com/modelcontextprotocol/go-sdk/mcp"
 "github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
 "github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type ID struct { ID int `json:"id" jsonschema:"positive library file or job ID"` }
type Empty struct{}
type Preset struct { Source string `json:"source"`; ID string `json:"id"` }
type Slice struct {
 ID int `json:"id"`
 Plate int `json:"plate" jsonschema:"0 for all plates or 1-based plate index"`
 Printer Preset `json:"printer"`
 Process Preset `json:"process"`
 Filaments []Preset `json:"filaments"`
}
type Compare struct { Original int `json:"original"`; Result int `json:"result"` }
type Preview struct { ID int `json:"id"`; Plate int `json:"plate"` }
type Output struct { Data any `json:"data"` }

func validPreset(p Preset)bool{return (p.Source=="standard"||p.Source=="local")&&p.ID!=""}
func main(){
 base,key,token:=os.Getenv("BAMBUDDY_URL"),os.Getenv("BAMBUDDY_API_KEY"),os.Getenv("MCP_TOKEN")
 u,e:=url.Parse(base);if e!=nil||u.Host==""||u.User!=nil||u.RawQuery!=""||u.Fragment!=""||(u.Scheme!="http"&&u.Scheme!="https")||len(key)==0||len(token)<32{log.Fatal("configure BAMBUDDY_URL, BAMBUDDY_API_KEY and MCP_TOKEN (at least 32 characters)")}
 c:=bambuddy.New(base,key)
 s:=mcp.NewServer(&mcp.Implementation{Name:"bambuddy-mcp",Version:"0.1.0"},nil)
 mcp.AddTool(s,&mcp.Tool{Name:"list_files",Description:"List library files"},func(ctx context.Context,_ *mcp.CallToolRequest,_ Empty)(*mcp.CallToolResult,Output,error){v,e:=c.JSON(ctx,"GET","/library/files?recursive=true",nil);return nil,Output{v},e})
 mcp.AddTool(s,&mcp.Tool{Name:"slice_model",Description:"Slice a 3MF with embedded settings, no auto arrangement or orientation. Requires matching local or standard preset references. Does not print."},func(ctx context.Context,_ *mcp.CallToolRequest,in Slice)(*mcp.CallToolResult,Output,error){
 if in.ID<1||in.Plate<0||!validPreset(in.Printer)||!validPreset(in.Process)||len(in.Filaments)==0||len(in.Filaments)>32{return nil,Output{},fmt.Errorf("invalid slice parameters")}
 for _,p:=range in.Filaments{if !validPreset(p){return nil,Output{},fmt.Errorf("invalid filament preset")}}
 data,e:=c.Download(ctx,in.ID);if e!=nil{return nil,Output{},e};if _,e=analysis.Member(data,"Metadata/project_settings.config",8<<20);e!=nil{return nil,Output{},fmt.Errorf("embedded project settings required: %w",e)}
 v,e:=c.JSON(ctx,"POST",fmt.Sprintf("/library/files/%d/slice",in.ID),map[string]any{"plate":in.Plate,"printer_preset":in.Printer,"process_preset":in.Process,"filament_presets":in.Filaments,"use_embedded_settings":true,"export_3mf":true,"auto_arrange":false,"auto_orient":false});return nil,Output{v},e
 })
 mcp.AddTool(s,&mcp.Tool{Name:"get_slice_status",Description:"Poll a slice job by job ID"},func(ctx context.Context,_ *mcp.CallToolRequest,in ID)(*mcp.CallToolResult,Output,error){if in.ID<1{return nil,Output{},fmt.Errorf("invalid job ID")};v,e:=c.JSON(ctx,"GET",fmt.Sprintf("/slice-jobs/%d",in.ID),nil);return nil,Output{v},e})
 mcp.AddTool(s,&mcp.Tool{Name:"get_slice_report",Description:"Extract per-plate estimates, filament and recorded warnings from sliced library file"},func(ctx context.Context,_ *mcp.CallToolRequest,in ID)(*mcp.CallToolResult,analysis.Report,error){b,e:=c.Download(ctx,in.ID);if e!=nil{return nil,analysis.Report{},e};v,e:=analysis.Parse(b);return nil,v,e})
 mcp.AddTool(s,&mcp.Tool{Name:"inspect_3mf",Description:"Read embedded project settings"},func(ctx context.Context,_ *mcp.CallToolRequest,in ID)(*mcp.CallToolResult,Output,error){v,e:=settings(ctx,c,in.ID);return nil,Output{v},e})
 mcp.AddTool(s,&mcp.Tool{Name:"compare_settings",Description:"Compare embedded project setting values, not geometry or object overrides"},func(ctx context.Context,_ *mcp.CallToolRequest,in Compare)(*mcp.CallToolResult,Output,error){a,e:=settings(ctx,c,in.Original);if e!=nil{return nil,Output{},e};b,e:=settings(ctx,c,in.Result);if e!=nil{return nil,Output{},e};d:=map[string]any{};for k,v:=range a{w,ok:=b[k];if !ok||string(v)!=string(w){d[k]=map[string]any{"original":v,"result":w}}};for k,w:=range b{if _,ok:=a[k];!ok{d[k]=map[string]any{"original":nil,"result":w}}};return nil,Output{d},nil})
 mcp.AddTool(s,&mcp.Tool{Name:"get_plate_preview",Description:"Return embedded PNG plate preview, not a layer rendering"},func(ctx context.Context,_ *mcp.CallToolRequest,in Preview)(*mcp.CallToolResult,Empty,error){if in.Plate<1{return nil,Empty{},fmt.Errorf("invalid plate")};b,e:=c.Download(ctx,in.ID);if e!=nil{return nil,Empty{},e};p,e:=analysis.Member(b,fmt.Sprintf("Metadata/plate_%d.png",in.Plate),2<<20);if e!=nil{return nil,Empty{},e};return &mcp.CallToolResult{Content:[]mcp.Content{&mcp.ImageContent{Data:p,MIMEType:"image/png"}}},Empty{},nil})
 handler:=mcp.NewStreamableHTTPHandler(func(*http.Request)*mcp.Server{return s},&mcp.StreamableHTTPOptions{Stateless:true,JSONResponse:true})
 mux:=http.NewServeMux()
 mux.Handle("/mcp",handler)
 // Explicit authenticated binary transfer, independent of MCP tool result size.
 mux.HandleFunc("POST /files",func(w http.ResponseWriter,r *http.Request){b,e:=readLimited(w,r);if e!=nil{http.Error(w,"invalid upload",400);return};name:=r.URL.Query().Get("name");if _,e=analysis.Member(b,"[Content_Types].xml",1<<20);e!=nil{http.Error(w,"invalid 3MF",400);return};v,e:=c.Upload(r.Context(),name,b);if e!=nil{http.Error(w,"upload failed",502);return};w.Header().Set("Content-Type","application/json");json.NewEncoder(w).Encode(v)})
 mux.HandleFunc("GET /files/{id}",func(w http.ResponseWriter,r *http.Request){var id int;if _,e:=fmt.Sscanf(r.PathValue("id"),"%d",&id);e!=nil||id<1||fmt.Sprint(id)!=r.PathValue("id"){http.Error(w,"invalid ID",400);return};b,e:=c.Download(r.Context(),id);if e!=nil{http.Error(w,"download failed",502);return};w.Header().Set("Content-Type","application/octet-stream");w.Header().Set("Content-Disposition",fmt.Sprintf("attachment; filename=\"%d.3mf\"",id));w.Write(b)})
 slots:=make(chan struct{},2)
 protected:=http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
 if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")),[]byte("Bearer "+token))!=1{w.Header().Set("WWW-Authenticate","Bearer");http.Error(w,"unauthorized",401);return}
 if r.Header.Get("Origin")!=""{http.Error(w,"browser origin not allowed",403);return}
 select{case slots<-struct{}{}:defer func(){<-slots}();default:http.Error(w,"busy",429);return}
 r.Body=http.MaxBytesReader(w,r.Body,1<<20)
 if r.URL.Path=="/files"&&r.Method=="POST"{ /* binary upload has its own limit; handled separately below */ }
 mux.ServeHTTP(w,r)
 })
 // Apply larger body limit only to the dedicated authenticated upload endpoint.
 outer:=http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){if r.URL.Path=="/files"&&r.Method=="POST"{
 if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")),[]byte("Bearer "+token))!=1||r.Header.Get("Origin")!=""{http.Error(w,"unauthorized",401);return}
 select{case slots<-struct{}{}:defer func(){<-slots}();default:http.Error(w,"busy",429);return};mux.ServeHTTP(w,r);return};protected.ServeHTTP(w,r)})
 addr:=os.Getenv("LISTEN_ADDR");if addr==""{addr=":8080"}
 srv:=&http.Server{Addr:addr,Handler:outer,ReadHeaderTimeout:5*time.Second,ReadTimeout:120*time.Second,WriteTimeout:120*time.Second,IdleTimeout:60*time.Second}
 log.Fatal(srv.ListenAndServe())
}
func settings(ctx context.Context,c *bambuddy.Client,id int)(map[string]json.RawMessage,error){b,e:=c.Download(ctx,id);if e!=nil{return nil,e};p,e:=analysis.Member(b,"Metadata/project_settings.config",8<<20);if e!=nil{return nil,e};var v map[string]json.RawMessage;e=json.Unmarshal(p,&v);return v,e}
func readLimited(w http.ResponseWriter,r *http.Request)([]byte,error){r.Body=http.MaxBytesReader(w,r.Body,bambuddy.MaxFile);defer r.Body.Close();return io.ReadAll(r.Body)}
