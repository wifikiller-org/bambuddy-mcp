package analysis

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
)

type ProfileBundleIdentity struct {
	SlicerVersion         string `json:"slicer_version"`
	BundleDigest          string `json:"bundle_sha256"`
	Provenance            string `json:"provenance"`
	Integrity             string `json:"integrity"`
	RunningSlicerIdentity string `json:"running_slicer_identity"`
}

type ProfileRecord struct {
	Scope      string
	Name       string
	Data       json.RawMessage
	Companions []json.RawMessage
}

// ProfileProvider supplies immutable profile records, not evidence that the
// running sidecar uses them. Scope is "vendor" or "library".
type ProfileProvider interface {
	Identity() ProfileBundleIdentity
	Lookup(context.Context, string, string, string) (ProfileRecord, error)
}

// ResolveProvidedProfile resolves names with vendor-first, library-only-after-
// entry lookup. The provider owns lookup semantics and returns actual scope.
func ResolveProvidedProfile(ctx context.Context, provider ProfileProvider, category, name string) (ResolvedProfileBundle, error) {
	identity := provider.Identity()
	bundle := ProfileBundle{SlicerVersion: identity.SlicerVersion, Category: category, Profiles: map[string]json.RawMessage{}, Companions: map[string][]json.RawMessage{}}
	seen := map[string]bool{}
	scope, current := "vendor", name
	var firstAlias string
	var firstName json.RawMessage
	for depth := 0; ; depth++ {
		if depth >= 64 {
			return ResolvedProfileBundle{}, fmt.Errorf("profile inheritance depth exceeds 64")
		}
		record, err := provider.Lookup(ctx, category, scope, current)
		if err != nil {
			return ResolvedProfileBundle{}, err
		}
		if record.Name != current || (record.Scope != "vendor" && record.Scope != "library") {
			return ResolvedProfileBundle{}, fmt.Errorf("provider returned invalid identity for %q", current)
		}
		alias := record.Scope + ":" + record.Name
		if seen[alias] {
			return ResolvedProfileBundle{}, fmt.Errorf("profile inheritance cycle at %q", alias)
		}
		seen[alias] = true
		values, err := decodeProfileObject(record.Data)
		if err != nil {
			return ResolvedProfileBundle{}, fmt.Errorf("profile %q: %w", alias, err)
		}
		if raw, ok := values["name"]; ok {
			var declared string
			if json.Unmarshal(raw, &declared) != nil || declared != current {
				return ResolvedProfileBundle{}, fmt.Errorf("profile identity does not match %q", alias)
			}
			if depth == 0 {
				firstName = append(json.RawMessage(nil), raw...)
			}
			values["name"], _ = json.Marshal(alias)
		}
		parent := ""
		if raw, ok := values["inherits"]; ok {
			if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || json.Unmarshal(raw, &parent) != nil {
				return ResolvedProfileBundle{}, fmt.Errorf("profile %q has invalid parent", alias)
			}
		}
		if depth == 0 {
			firstAlias = alias
		}
		if parent != "" {
			next, err := provider.Lookup(ctx, category, record.Scope, parent)
			if err != nil {
				return ResolvedProfileBundle{}, err
			}
			values["inherits"], _ = json.Marshal(next.Scope + ":" + next.Name)
		}
		bundle.Profiles[alias], err = json.Marshal(values)
		if err != nil {
			return ResolvedProfileBundle{}, err
		}
		bundle.Companions[alias] = record.Companions
		if parent == "" {
			break
		}
		scope, current = record.Scope, parent
	}
	resolved, err := ResolveProfileBundle(bundle, identity.SlicerVersion, firstAlias)
	if err != nil {
		return resolved, err
	}
	resolved.Name = name
	if firstName != nil {
		resolved.Values["name"] = firstName
	}
	return resolved, nil
}
