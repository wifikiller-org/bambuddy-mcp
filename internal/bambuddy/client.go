package bambuddy
import("bytes";"context";"encoding/json";"fmt";"io";"net/http";"strings";"time";"mime/multipart";"path/filepath")
const MaxFile = 64 << 20
type Client struct { Base, Key string; HTTP *http.Client }
func New(base,key string)*Client{return &Client{strings.TrimRight(base,"/"),key,&http.Client{Timeout:90*time.Second,CheckRedirect:func(*http.Request,[]*http.Request)error{return http.ErrUseLastResponse}}}}
func(c *Client) request(ctx context.Context,method,path,kind string,body io.Reader,limit int64)([]byte,error){
 req,e:=http.NewRequestWithContext(ctx,method,c.Base+"/api/v1"+path,body);if e!=nil{return nil,e};req.Header.Set("X-API-Key",c.Key);if kind!=""{req.Header.Set("Content-Type",kind)}
 res,e:=c.HTTP.Do(req);if e!=nil{return nil,e};defer res.Body.Close()
 if res.StatusCode<200||res.StatusCode>=300{return nil,fmt.Errorf("BamBuddy HTTP %d",res.StatusCode)}
 b,e:=io.ReadAll(io.LimitReader(res.Body,limit+1));if int64(len(b))>limit{return nil,fmt.Errorf("response too large")};return b,e
}
func(c *Client) JSON(ctx context.Context,method,path string,input any)(any,error){
 var body io.Reader;if input!=nil{b,e:=json.Marshal(input);if e!=nil{return nil,e};body=bytes.NewReader(b)}
 b,e:=c.request(ctx,method,path,"application/json",body,4<<20);if e!=nil{return nil,e};var out any;e=json.Unmarshal(b,&out);return out,e
}
func(c *Client) Download(ctx context.Context,id int)([]byte,error){if id<1{return nil,fmt.Errorf("invalid file ID")};return c.request(ctx,"GET",fmt.Sprintf("/library/files/%d/download",id),"",nil,MaxFile)}
func(c *Client) Upload(ctx context.Context,name string,data []byte)(any,error){
 if len(data)>MaxFile||len(data)==0||filepath.Base(name)!=name||strings.ContainsAny(name,"\\\r\n")||!strings.HasSuffix(strings.ToLower(name),".3mf"){return nil,fmt.Errorf("invalid 3MF name or size")}
 var b bytes.Buffer;w:=multipart.NewWriter(&b);p,e:=w.CreateFormFile("file",name);if e!=nil{return nil,e};if _,e=p.Write(data);e!=nil{return nil,e};if e=w.Close();e!=nil{return nil,e}
 raw,e:=c.request(ctx,"POST","/library/files",w.FormDataContentType(),&b,4<<20);if e!=nil{return nil,e};var out any;e=json.Unmarshal(raw,&out);return out,e
}
