package analysis

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestRetargetEqualSerializedValueWithoutEffectiveEvidence(t *testing.T) {
	for _, value := range []string{`["200"]`, `["180"]`} {
		t.Run(value, func(t *testing.T) {
			source, req := retargetFixture(t)
			source = retargetEditedSettings(t, source, func(settings map[string]json.RawMessage) {
				settings["circle_compensation_speed"] = json.RawMessage(value)
			})
			req.Filaments[0].Values["circle_compensation_speed"] = json.RawMessage(value)
			_, _, err := RetargetProject(context.Background(), source, req)
			if err == nil || !strings.Contains(err.Error(), "effective equivalence") {
				t.Fatalf("unverified no-op accepted: %v", err)
			}
		})
	}
}
