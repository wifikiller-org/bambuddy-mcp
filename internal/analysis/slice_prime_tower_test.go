package analysis

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEmbeddedPrimeTowerConfig(t *testing.T) {
	source := &SliceExpectation{EmbeddedSettings: true, Settings: map[string]json.RawMessage{"enable_prime_tower": json.RawMessage(`"1"`)}}
	for _, tc := range []struct {
		name, gcode        string
		missing, different bool
	}{
		{"matches", "; enable_prime_tower = 1\n", false, false},
		{"missing", "; layer_height = 0.16\n", true, false},
		{"different", "; enable_prime_tower = 0\n", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := SliceValidation{ExpectedSliced: []int{1}, Evidence: map[string]string{}}
			compareGCodeConfig(source, map[int][]byte{1: []byte("; CONFIG_BLOCK_START\n" + tc.gcode + "; CONFIG_BLOCK_END\n")}, &out)
			if got := strings.Contains(strings.Join(out.Unknown, " "), "enable_prime_tower"); got != tc.missing {
				t.Fatalf("unknown: %v", out.Unknown)
			}
			if got := strings.Contains(strings.Join(out.Failures, " "), "enable_prime_tower"); got != tc.different {
				t.Fatalf("failures: %v", out.Failures)
			}
		})
	}
}
