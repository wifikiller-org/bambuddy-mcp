package main

import (
 "context"
 "fmt"
 "net/http"
 "net/http/httptest"
 "testing"

 "github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

func TestDeleteLibraryFile(t *testing.T){
 for _,tc:=range []struct{name,filename string; external,remain,failVerify bool; wantDelete,wantOK bool}{
  {"success","CO2 x16 grid 2x2.3mf",false,false,false,true,true},
  {"wrong filename","other.3mf",false,false,false,false,false},
  {"external","CO2 x16 grid 2x2.3mf",true,false,false,false,false},
  {"still visible","CO2 x16 grid 2x2.3mf",false,true,false,true,false},
  {"verification failed","CO2 x16 grid 2x2.3mf",false,false,true,true,false},
 }{t.Run(tc.name,func(t *testing.T){
  deletes:=0
  server:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
   if r.Header.Get("X-API-Key")!="test"{t.Error("wrong key")}
   switch {
   case r.Method=="GET"&&r.URL.Path=="/api/v1/library/files/21":
    fmt.Fprintf(w,`{"id":21,"filename":"CO2 x16 grid 2x2.3mf","is_external":%t}`,tc.external)
   case r.Method=="DELETE"&&r.URL.Path=="/api/v1/library/files/21":
    deletes++;fmt.Fprint(w,`{"success":true}`)
   case r.Method=="GET"&&r.URL.Path=="/api/v1/library/files"&&r.URL.Query().Get("include_root")=="false":
    if tc.failVerify{http.Error(w,"unavailable",503);return}
    if tc.remain{fmt.Fprint(w,`[{"id":21}]`)}else{fmt.Fprint(w,`[{"id":20}]`)}
   default:t.Errorf("unexpected request %s %s",r.Method,r.URL);http.NotFound(w,r)
   }
  }))
  defer server.Close()
  v,e:=deleteLibraryFile(context.Background(),bambuddy.New(server.URL,"test"),DeleteFileInput{21,tc.filename})
  if (e==nil)!=tc.wantOK||v.Verified!=tc.wantOK||(deletes==1)!=tc.wantDelete||deletes>1{t.Fatalf("result=%+v error=%v deletes=%d",v,e,deletes)}
 })}
}
