package analysis

import (
	"math"
	"testing"
)

func TestAggregateFilamentUsage(t *testing.T) {
	ptr := func(n float64) *float64 { return &n }
	one := Filament{ID: 1, UsedGrams: ptr(6.12), UsedMeters: ptr(2.12345)}
	two := Filament{ID: 2, UsedGrams: ptr(16.83), UsedMeters: ptr(5.9)}
	for _, tc := range []struct {
		name      string
		plates    []Plate
		grams, mm *float64
		conflict  bool
	}{
		{"multiple plates and positions", []Plate{{Filaments: []Filament{one, two}}, {Filaments: []Filament{one, two}}}, ptr(45.9), ptr(16046.9), false},
		{"independent total differs", []Plate{{RecordedGrams: ptr(22.99), Filaments: []Filament{one, two}}}, ptr(22.99), ptr(8023.45), true},
		{"duplicate position", []Plate{{RecordedGrams: ptr(22.95), Filaments: []Filament{one, one}}}, ptr(22.95), nil, false},
		{"missing values", []Plate{{Filaments: []Filament{{ID: 1, UsedMeters: ptr(0)}}}}, nil, ptr(0), false},
		{"missing plate lengths", []Plate{{Filaments: []Filament{one}}, {RecordedGrams: ptr(4)}}, ptr(10.12), nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := (Report{Plates: tc.plates}).filamentUsage()
			equal := func(a, b *float64) bool {
				if a == nil || b == nil {
					return a == b
				}
				return math.Abs(*a-*b) < 1e-9
			}
			if !equal(got.Grams, tc.grams) || !equal(got.Millimeters, tc.mm) || (len(got.Issues) != 0) != tc.conflict {
				t.Fatalf("unexpected totals %+v", got)
			}
		})
	}
}
