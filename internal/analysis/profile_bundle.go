package analysis

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
)

// ProfileBundle is an explicitly supplied snapshot. Its version is a claim
// from its provider, not evidence of the running slicer's version.
type ProfileBundle struct {
	SlicerVersion string
	Category      string
	Profiles      map[string]json.RawMessage
	Companions    map[string][]json.RawMessage
}

type ResolvedProfileBundle struct {
	SlicerVersion     string                     `json:"slicer_version"`
	Category          string                     `json:"category"`
	Name              string                     `json:"name"`
	Chain             []string                   `json:"inheritance_chain"`
	Values            map[string]json.RawMessage `json:"values"`
	LegacyConversions []ProfileLegacyConversion  `json:"legacy_conversions,omitempty"`
}

type ProfileLegacyConversion struct {
	Profile string `json:"profile"`
	From    string `json:"from"`
	To      string `json:"to"`
	Source  string `json:"source"`
}

// ResolveProfileBundle flattens a named, version-matched profile snapshot.
// It does not establish that the snapshot belongs to the running sidecar.
func ResolveProfileBundle(bundle ProfileBundle, expectedVersion, name string) (ResolvedProfileBundle, error) {
	result := ResolvedProfileBundle{SlicerVersion: bundle.SlicerVersion, Category: bundle.Category, Name: name}
	if expectedVersion == "" || bundle.SlicerVersion != expectedVersion {
		return result, fmt.Errorf("profile bundle version %q does not match required slicer version %q", bundle.SlicerVersion, expectedVersion)
	}
	if bundle.Category != "machine" && bundle.Category != "filament" && bundle.Category != "process" {
		return result, fmt.Errorf("unsupported profile category %q", bundle.Category)
	}
	if name == "" || strings.TrimSpace(name) != name {
		return result, fmt.Errorf("an exact profile name is required")
	}
	visiting := map[string]bool{}
	var resolve func(string) (map[string]json.RawMessage, error)
	resolve = func(current string) (map[string]json.RawMessage, error) {
		if visiting[current] {
			return nil, fmt.Errorf("profile inheritance cycle at %q", current)
		}
		if len(visiting) >= 64 {
			return nil, fmt.Errorf("profile inheritance depth exceeds 64")
		}
		raw, ok := bundle.Profiles[current]
		if !ok {
			return nil, fmt.Errorf("missing %s profile %q", bundle.Category, current)
		}
		values, err := decodeProfileObject(raw)
		if err != nil {
			return nil, fmt.Errorf("profile %q: %w", current, err)
		}
		if declared, ok := values["name"]; ok {
			var profileName string
			if json.Unmarshal(declared, &profileName) != nil || profileName != current {
				return nil, fmt.Errorf("profile identity does not match %q", current)
			}
		}
		if declared, ok := values["type"]; ok {
			var profileType string
			if json.Unmarshal(declared, &profileType) != nil || profileType != bundle.Category {
				return nil, fmt.Errorf("profile %q has incompatible category", current)
			}
		}
		if declared, ok := values["instantiation"]; ok && current == name {
			var concrete string
			if json.Unmarshal(declared, &concrete) != nil || concrete != "true" {
				return nil, fmt.Errorf("profile %q is not an instantiable target", current)
			}
		}
		visiting[current] = true
		defer delete(visiting, current)
		var parent string
		if rawParent, ok := values["inherits"]; ok {
			if bytes.Equal(bytes.TrimSpace(rawParent), []byte("null")) || json.Unmarshal(rawParent, &parent) != nil {
				return nil, fmt.Errorf("profile %q has invalid parent", current)
			}
		}
		var merged map[string]json.RawMessage
		if parent != "" {
			merged, err = resolve(parent)
			if err != nil {
				return nil, err
			}
		} else {
			merged = map[string]json.RawMessage{}
		}
		templateValues := map[string]json.RawMessage{}
		for _, rawTemplate := range bundle.Companions[current] {
			template, err := decodeProfileObject(rawTemplate)
			if err != nil {
				return nil, fmt.Errorf("profile %q companion: %w", current, err)
			}
			if declared, ok := template["type"]; ok {
				var profileType string
				if json.Unmarshal(declared, &profileType) != nil || profileType != bundle.Category {
					return nil, fmt.Errorf("profile %q companion has incompatible category", current)
				}
			}
			for key, value := range template {
				if slices.Contains([]string{"name", "inherits", "instantiation", "type", "from"}, key) {
					continue
				}
				if _, exists := templateValues[key]; exists {
					return nil, fmt.Errorf("profile %q has ambiguous companion setting %q", current, key)
				}
				templateValues[key] = value
			}
		}
		for key, value := range templateValues {
			if _, present := values[key]; !present {
				values[key] = value
			}
		}
		for key, value := range values {
			if key != "inherits" && (key != "name" && key != "instantiation" || current == name) {
				merged[key] = value
			}
		}
		result.Chain = append(result.Chain, current)
		return merged, nil
	}
	values, err := resolve(name)
	if err != nil {
		return result, err
	}
	result.Values = values
	return result, nil
}

func decodeProfileObject(raw []byte) (map[string]json.RawMessage, error) {
	if len(raw) > 8<<20 {
		return nil, fmt.Errorf("profile exceeds size limit")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return nil, fmt.Errorf("profile must be a JSON object")
	}
	values := map[string]json.RawMessage{}
	for decoder.More() {
		token, err = decoder.Token()
		if err != nil {
			return nil, fmt.Errorf("invalid profile key: %w", err)
		}
		key, ok := token.(string)
		if !ok {
			return nil, fmt.Errorf("invalid profile key")
		}
		if _, exists := values[key]; exists {
			return nil, fmt.Errorf("duplicate profile key %q", key)
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, fmt.Errorf("invalid profile value %q: %w", key, err)
		}
		values[key] = value
	}
	if token, err = decoder.Token(); err != nil || token != json.Delim('}') {
		return nil, fmt.Errorf("invalid profile object")
	}
	if err := decoder.Decode(&token); err != io.EOF {
		return nil, fmt.Errorf("invalid trailing profile data")
	}
	return values, nil
}
