package analysis

import (
	"archive/zip"
	"bytes"
	"context"
	"github.com/wifikiller-org/bambuddy-mcp/internal/testfixtures"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	w, e := z.Create("Metadata/slice_info.config")
	if e != nil {
		t.Fatal(e)
	}
	_, e = w.Write([]byte(`<config><header><header_item key="X-BBL-Client-Version" value="02.09.01.70"/></header><plate><metadata key="index" value="1"/><metadata key="prediction" value="18786"/><metadata key="weight" value="64.86"/><metadata key="first_layer_time" value="-28.48"/><warning msg="not_support_traditional_timelapse" level="2" error_code="10018003"/></plate></config>`))
	if e != nil {
		t.Fatal(e)
	}
	if e = z.Close(); e != nil {
		t.Fatal(e)
	}
	r, e := Parse(b.Bytes())
	if e != nil {
		t.Fatal(e)
	}
	if r.Seconds != 18786 || r.Grams != 64.86 || r.Plates[0].FirstLayerSeconds != nil || r.Plates[0].Warnings[0].Code != "10018003" {
		t.Fatalf("unexpected report: %+v", r)
	}
}
func TestInvalidZIP(t *testing.T) {
	if _, e := Parse([]byte("invalid")); e == nil {
		t.Fatal("expected error")
	}
}

type cancelOnSecondCheck struct {
	context.Context
	cancel context.CancelFunc
	checks int
}

func (c *cancelOnSecondCheck) Err() error {
	c.checks++
	if c.checks == 2 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestLayerEvidenceCancellationSkipsUnreadPlates(t *testing.T) {
	t.Run("before extraction", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		report := Report{Plates: []Plate{{Index: 1}, {Index: 2}}}
		report.AddLayerEvidence(ctx, []byte("invalid archive must not be read"))
		for _, key := range []string{"1", "2"} {
			evidence := report.PathEvidence[key]
			if evidence.State != "unavailable" || evidence.Error != context.Canceled.Error() || evidence.Summary != nil {
				t.Fatalf("plate %s: %+v", key, evidence)
			}
		}
	})
	t.Run("during first plate parsing", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		canceled := &cancelOnSecondCheck{Context: ctx, cancel: cancel}
		data := testfixtures.Zip(map[string]string{"Metadata/plate_1.gcode": strings.Repeat("; comment\n", 8192)})
		report := Report{Plates: []Plate{{Index: 1}, {Index: 2}}}
		report.AddLayerEvidence(canceled, data)
		for _, key := range []string{"1", "2"} {
			evidence := report.PathEvidence[key]
			if evidence.Error != context.Canceled.Error() || evidence.Summary != nil {
				t.Fatalf("plate %s: %+v", key, evidence)
			}
		}
	})
}
