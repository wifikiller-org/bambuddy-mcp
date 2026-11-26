package main
import("context";"fmt";"math";"encoding/json"
"github.com/modelcontextprotocol/go-sdk/mcp"
"github.com/wifikiller-org/bambuddy-mcp/internal/analysis"
"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy")
func filterProfiles(v any,printer string)any{
 root,ok:=v.(map[string]any);if !ok{return v}
 for _,key:=range []string{"standard","local","cloud","orca_cloud"}{group,ok:=root[key].(map[string]any);if !ok{continue};for _,kind:=range []string{"printer","process","filament"}{rows,ok:=group[kind].([]any);if !ok{continue};kept:=[]any{};for _,r:=range rows{p,ok:=r.(map[string]any);if !ok{continue};if kind=="printer"{if p["id"]==printer{kept=append(kept,r)};continue};if a,ok:=p["compatible_printers"].([]any);ok{for _,x:=range a{if x==printer{kept=append(kept,r);break}}}};group[kind]=kept}}
 return root
}
type JobCheck struct{JobID int `json:"job_id"`}
type JobComparison struct{FileID int `json:"file_id"`;JobGrams float64 `json:"job_grams"`;ReportGrams float64 `json:"report_grams"`;DifferenceGrams float64 `json:"difference_grams"`;Mismatch bool `json:"mismatch"`;JobSeconds int64 `json:"job_seconds"`;ReportSeconds int64 `json:"report_seconds"`}
func registerJobCheck(s *mcp.Server,c *bambuddy.Client){
 mcp.AddTool(s,&mcp.Tool{Name:"compare_job_report",Description:"Compare completed BamBuddy slice job totals to the actual sliced 3MF metadata."},func(ctx context.Context,_ *mcp.CallToolRequest,in JobCheck)(*mcp.CallToolResult,JobComparison,error){
 var out JobComparison;if in.JobID<1{return nil,out,fmt.Errorf("invalid job ID")}
 v,e:=c.JSON(ctx,"GET",fmt.Sprintf("/slice-jobs/%d",in.JobID),nil);if e!=nil{return nil,out,e};raw,e:=json.Marshal(v);if e!=nil{return nil,out,e}
 var j struct{Status string `json:"status"`;Result struct{ID int `json:"library_file_id"`;Grams *float64 `json:"filament_used_g"`;Seconds *int64 `json:"print_time_seconds"`} `json:"result"`}
 if e=json.Unmarshal(raw,&j);e!=nil{return nil,out,e};if j.Status!="completed"||j.Result.ID<1||j.Result.Grams==nil||j.Result.Seconds==nil{return nil,out,fmt.Errorf("completed job with totals required")}
 b,e:=c.Download(ctx,j.Result.ID);if e!=nil{return nil,out,e};r,e:=analysis.Parse(b);if e!=nil{return nil,out,e};d:=r.Grams-*j.Result.Grams
 out=JobComparison{j.Result.ID,*j.Result.Grams,r.Grams,d,math.Abs(d)>0.1||*j.Result.Seconds!=r.Seconds,*j.Result.Seconds,r.Seconds};return nil,out,nil
 })
}
