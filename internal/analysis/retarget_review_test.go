package analysis

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func retargetEditedSettings(t *testing.T, source []byte, edit func(map[string]json.RawMessage)) []byte {
	t.Helper()
	archive, err := OpenProjectArchive(source)
	if err != nil {
		t.Fatal(err)
	}
	settings, err := ReadProjectConfig(archive)
	if err != nil {
		t.Fatal(err)
	}
	edit(settings)
	raw, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	result, err := archive.ReplaceSettings(map[string][]byte{ProjectSettingsMember: raw})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestRetargetAdditionalReviewGuards(t *testing.T) {
	for _, tc := range []struct {
		name, key, value, want string
	}{
		{"mixed slot", "filament_is_mixed", `["1"]`, "filament_is_mixed"},
		{"null mixed slot", "filament_is_mixed", `[null]`, "filament_is_mixed"},
		{"machine inheritance", "inherits_group", `["process","","old printer"]`, "inherits_group"},
		{"filament inheritance", "inherits_group", `["process","old filament",""]`, "inherits_group"},
		{"null inheritance", "inherits_group", `["process",null,""]`, "inherits_group"},
		{"source host", "print_host", `"https://printer.local"`, "print_host"},
		{"source secret", "printhost_password", `"private"`, "printhost_password"},
		{"source malformed host", "printhost_apikey", `null`, "printhost_apikey"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source, req := retargetFixture(t)
			source = retargetEditedSettings(t, source, func(settings map[string]json.RawMessage) {
				settings[tc.key] = json.RawMessage(tc.value)
			})
			if _, _, err := RetargetProject(context.Background(), source, req); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
	t.Run("preserve process inheritance", func(t *testing.T) {
		source, req := retargetFixture(t)
		source = retargetEditedSettings(t, source, func(settings map[string]json.RawMessage) {
			settings["inherits_group"] = json.RawMessage(`["process","",""]`)
		})
		if _, _, err := RetargetProject(context.Background(), source, req); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("missing target without overrides", func(t *testing.T) {
		source, req := retargetFixture(t)
		source = retargetEditedSettings(t, source, func(settings map[string]json.RawMessage) {
			delete(settings, "different_settings_to_system")
		})
		delete(req.Filaments[0].Values, "filament_flow_ratio")
		if _, _, err := RetargetProject(context.Background(), source, req); err == nil || !strings.Contains(err.Error(), "filament_flow_ratio") {
			t.Fatalf("missing target value accepted: %v", err)
		}
	})
	t.Run("do not import target credentials", func(t *testing.T) {
		source, req := retargetFixture(t)
		source = retargetEditedSettings(t, source, func(settings map[string]json.RawMessage) {
			settings["print_host"] = json.RawMessage(`""`)
		})
		req.Machine.Values["printhost_password"] = json.RawMessage(`"private"`)
		req.Filaments[0].Values["printhost_apikey"] = json.RawMessage(`"private"`)
		result, output, err := RetargetProject(context.Background(), source, req)
		if err != nil {
			t.Fatal(err)
		}
		archive, err := OpenProjectArchive(output)
		if err != nil {
			t.Fatal(err)
		}
		settings, err := ReadProjectConfig(archive)
		if err != nil || settings["printhost_password"] != nil || settings["printhost_apikey"] != nil {
			t.Fatal("secret present in output settings")
		}
		raw, err := json.Marshal(result)
		if err != nil || strings.Contains(string(raw), "private") {
			t.Fatal("secret present in diff")
		}
	})
	t.Run("unsupported target exclusion", func(t *testing.T) {
		source, req := retargetFixture(t)
		req.Machine.Values["bed_exclude_area"] = json.RawMessage(`["1x1","2x2","3x3"]`)
		if _, _, err := RetargetProject(context.Background(), source, req); err == nil || !strings.Contains(err.Error(), "unsupported bed_exclude_area representation") {
			t.Fatalf("unsupported exclusion accepted: %v", err)
		}
	})
	for _, value := range []string{`"1"`, `"invalid"`, `null`} {
		t.Run("invalid belt "+value, func(t *testing.T) {
			source, req := retargetFixture(t)
			source = retargetEditedSettings(t, source, func(settings map[string]json.RawMessage) {
				settings["belt_printer"] = json.RawMessage(value)
			})
			req.Machine.Values["belt_printer"] = json.RawMessage(value)
			if _, _, err := RetargetProject(context.Background(), source, req); err == nil || !strings.Contains(err.Error(), "enabled or invalid belt_printer") {
				t.Fatalf("unsupported belt accepted: %v", err)
			}
		})
	}
}

func TestRetargetEqualDoesNotRoundJSONNumbers(t *testing.T) {
	if retargetEqual(json.RawMessage(`9007199254740992`), json.RawMessage(`9007199254740993`)) {
		t.Fatal("distinct large numbers compared equal")
	}

	if !retargetEqual(json.RawMessage(`{"value":[1,"x"]}`), json.RawMessage(`{ "value": [1, "x"] }`)) {
		t.Fatal("equivalent JSON compared unequal")
	}
}

func TestRetargetRejectsLegacyAliasPairs(t *testing.T) {
	for _, alias := range orca254LegacyAliases {
		t.Run(alias.from, func(t *testing.T) {
			source, req := retargetFixture(t)
			value := json.RawMessage(`"1"`)
			if alias.category == "filament" {
				value = json.RawMessage(`["1"]`)
				req.Filaments[0].Values[alias.to] = value
			} else {
				req.Machine.Values[alias.to] = value
			}
			source = retargetEditedSettings(t, source, func(settings map[string]json.RawMessage) {
				settings[alias.from] = value
			})
			if _, _, err := RetargetProject(context.Background(), source, req); err == nil || !strings.Contains(err.Error(), "assembled settings contain both legacy") {
				t.Fatalf("legacy alias conflict accepted: %v", err)
			}
		})
	}
}
