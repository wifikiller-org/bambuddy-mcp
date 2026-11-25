package main

import (
 "context"
 "net/http"
 "net/http/httptest"
 "testing"
 "github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)
func TestProtect(t *testing.T){
 h:=protect(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){w.WriteHeader(204)}),"secret")
 for _,tc:=range []struct{auth,origin string;want int}{{"","",401},{"Bearer wrong","",401},{"Bearer secret","https://other.example",403},{"Bearer secret","",204}}{
  r:=httptest.NewRequest("POST","/mcp",nil);r.Header.Set("Authorization",tc.auth);r.Header.Set("Origin",tc.origin)
  w:=httptest.NewRecorder();h.ServeHTTP(w,r);if w.Code!=tc.want{t.Errorf("got %d want %d",w.Code,tc.want)}
 }
}
func TestSliceGate(t *testing.T){
 status:="running";posts:=0
 s:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
  if r.Method=="POST"{posts++;w.Write([]byte(`{"job_id":7}`));return}
  w.Write([]byte(`{"status":"`+status+`"}`))
 }));defer s.Close()
 g:=&sliceGate{};c:=bambuddy.New(s.URL,"key");ctx:=context.Background()
 if _,e:=g.submit(ctx,c,"/library/files/1/slice",nil);e!=nil{t.Fatal(e)}
 if _,e:=g.submit(ctx,c,"/library/files/1/slice",nil);e==nil{t.Fatal("accepted overlapping job")}
 status="completed"
 if _,e:=g.submit(ctx,c,"/library/files/1/slice",nil);e!=nil{t.Fatal(e)}
 if posts!=2{t.Fatalf("posts: %d",posts)}
}
