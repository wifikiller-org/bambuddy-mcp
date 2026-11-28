package main

import (
 "context"
 "testing"
 "reflect"
)

type profileMock struct {
 rows []map[string]any
 writes int
 stale bool
}
func (m *profileMock) JSON(_ context.Context,method,path string,input any)(any,error){
 if method=="PUT"{m.writes++;if !m.stale{m.rows=input.([]map[string]any)}}
 out:=make([]any,0,len(m.rows));for _,r:=range m.rows{out=append(out,r)};return out,nil
}
func TestProfileWritePreservesOtherNozzles(t *testing.T){
 old:=map[string]any{"printer_model":"A1","nozzle_diameter":"0.4","slicer_filament":"old","slicer_filament_name":"old"}
 newRow:=map[string]any{"printer_model":"A1","nozzle_diameter":"0.2","slicer_filament":"new","slicer_filament_name":"new"}
 m:=&profileMock{rows:[]map[string]any{old}}
 _,e:=writeProfile(context.Background(),m,"/inventory/spools/3/filament-presets",newRow,[]string{"printer_model","nozzle_diameter"},presetFields)
 if e!=nil||m.writes!=1||len(m.rows)!=2||!reflect.DeepEqual(m.rows[0],old){t.Fatalf("preservation failed: %v %v",m.rows,e)}
 m.stale=true;newRow["slicer_filament"]="changed";newRow=pickProfile(newRow,presetFields);newRow["slicer_filament"]="another"
 _,e=writeProfile(context.Background(),m,"/inventory/spools/3/filament-presets",newRow,[]string{"printer_model","nozzle_diameter"},presetFields)
 if e==nil{t.Fatal("stale readback accepted")}
}
func TestProfileRejectDuplicate(t *testing.T){
 row:=map[string]any{"printer_model":"A1","nozzle_diameter":"0.2"}
 _,e:=mergeProfile([]map[string]any{row,row},row,[]string{"printer_model","nozzle_diameter"},presetFields)
 if e==nil{t.Fatal("duplicate accepted")}
}
func TestPrinterKPath(t *testing.T){
 if _,e:=printerKPath(PrinterKInput{PrinterID:1,Nozzle:"0.2"});e!=nil{t.Fatal(e)}
 if _,e:=printerKPath(PrinterKInput{PrinterID:1,Nozzle:"../"});e==nil{t.Fatal("invalid nozzle accepted")}
}
