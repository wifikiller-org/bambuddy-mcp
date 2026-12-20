package analysis

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"
)

const (
	profileBundleMaxFiles = 20000
	profileBundleMaxBytes = 256 << 20
	profileFileMaxBytes   = 8 << 20
	filamentLibrary       = "OrcaFilamentLibrary"
)

type localProfileKey struct {
	scope, category, name string
}

// LocalBundleProvider is an immutable in-memory snapshot of a read-only
// export. It never uses the digest as evidence about a running sidecar.
type LocalBundleProvider struct {
	identity       ProfileBundleIdentity
	profiles       map[localProfileKey]json.RawMessage
	templates      map[localProfileKey][]json.RawMessage
	namedTemplates map[localProfileKey]json.RawMessage
}

func (p *LocalBundleProvider) Identity() ProfileBundleIdentity { return p.identity }

func (p *LocalBundleProvider) Lookup(ctx context.Context, category, scope, name string) (ProfileRecord, error) {
	if err := ctx.Err(); err != nil {
		return ProfileRecord{}, err
	}
	if (scope != "vendor" && scope != "library") || (category != "machine" && category != "filament" && category != "process") || name == "" {
		return ProfileRecord{}, fmt.Errorf("invalid profile lookup")
	}
	key := localProfileKey{scope, category, name}
	data, found := p.profiles[key]
	if !found && scope == "vendor" && category == "filament" {
		key.scope = "library"
		data, found = p.profiles[key]
	}
	if !found {
		return ProfileRecord{}, fmt.Errorf("missing %s %s profile %q", scope, category, name)
	}
	result := ProfileRecord{Scope: key.scope, Name: name, Data: append(json.RawMessage(nil), data...)}
	values, err := decodeProfileObject(data)
	if err != nil {
		return ProfileRecord{}, fmt.Errorf("profile %q: %w", name, err)
	}
	templates := p.templates[key]
	if raw, declared := values["include"]; declared {
		var includes []string
		if err := json.Unmarshal(raw, &includes); err != nil || includes == nil {
			return ProfileRecord{}, fmt.Errorf("profile %q has invalid include list", name)
		}
		templates = nil
		seen := map[string]bool{}
		for _, include := range includes {
			template, ok := p.namedTemplates[localProfileKey{key.scope, category, include}]
			if include == "" || seen[include] || !ok {
				return ProfileRecord{}, fmt.Errorf("profile %q has missing or duplicate companion %q", name, include)
			}
			seen[include] = true
			templates = append(templates, template)
		}
	}
	for _, template := range templates {
		result.Companions = append(result.Companions, append(json.RawMessage(nil), template...))
	}
	return result, nil
}

// LoadLocalProfileBundle reads the parent of BBL and OrcaFilamentLibrary.
// The digest is SHA-256 over sorted, length-prefixed relative paths and file
// bytes. expectedDigest may be empty only for computing an initial digest.
func LoadLocalProfileBundle(ctx context.Context, directory, vendor, version, expectedDigest, provenance string) (*LocalBundleProvider, error) {
	if !fs.ValidPath(vendor) || strings.Contains(vendor, "/") || vendor == "." || vendor == filamentLibrary || version == "" || provenance == "" {
		return nil, fmt.Errorf("profile bundle requires an exact vendor, slicer version and provenance")
	}
	if expectedDigest != "" {
		b, err := hex.DecodeString(expectedDigest)
		if err != nil || len(b) != sha256.Size || expectedDigest != strings.ToLower(expectedDigest) {
			return nil, fmt.Errorf("expected profile bundle digest must be lowercase SHA-256")
		}
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, fmt.Errorf("open profile bundle: %w", err)
	}
	defer root.Close()
	files := map[string][]byte{}
	hash := sha256.New()
	var total int64
	entriesVisited := 1
	var visit func(string, fs.DirEntry) error
	visit = func(name string, entry fs.DirEntry) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if strings.Count(name, "/") > 64 {
			return fmt.Errorf("profile bundle directory limit exceeded")
		}
		if entry.IsDir() {
			dir, err := root.Open(name)
			if err != nil {
				return err
			}
			var entries []fs.DirEntry
			for {
				batch, readErr := dir.ReadDir(128)
				entriesVisited += len(batch)
				if entriesVisited > profileBundleMaxFiles*2 {
					dir.Close()
					return fmt.Errorf("profile bundle directory limit exceeded")
				}
				entries = append(entries, batch...)
				if readErr == io.EOF {
					break
				}
				if readErr != nil {
					dir.Close()
					return readErr
				}
				if err := ctx.Err(); err != nil {
					dir.Close()
					return err
				}
			}
			if err := dir.Close(); err != nil {
				return err
			}
			sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
			for _, child := range entries {
				if err := visit(path.Join(name, child.Name()), child); err != nil {
					return err
				}
			}
			return nil
		}
		if entry.Type()&fs.ModeSymlink != 0 || !entry.Type().IsRegular() {
			return fmt.Errorf("profile bundle contains a symlink or non-regular file %q", name)
		}
		if len(files) >= profileBundleMaxFiles {
			return fmt.Errorf("profile bundle exceeds file count limit")
		}
		f, err := root.Open(name)
		if err != nil {
			return err
		}
		info, statErr := f.Stat()
		if statErr != nil || !info.Mode().IsRegular() {
			f.Close()
			return fmt.Errorf("invalid profile bundle file %q", name)
		}
		data, readErr := io.ReadAll(io.LimitReader(f, profileFileMaxBytes+1))
		closeErr := f.Close()
		if readErr != nil {
			return readErr
		}
		if closeErr != nil {
			return closeErr
		}
		total += int64(len(data))
		if len(data) > profileFileMaxBytes || total > profileBundleMaxBytes {
			return fmt.Errorf("profile bundle resource limit exceeded at %q", name)
		}
		var length [8]byte
		binary.BigEndian.PutUint64(length[:], uint64(len(name)))
		hash.Write(length[:])
		hash.Write([]byte(name))
		binary.BigEndian.PutUint64(length[:], uint64(len(data)))
		hash.Write(length[:])
		hash.Write(data)
		files[name] = data
		return nil
	}
	rootInfo, err := fs.Stat(root.FS(), ".")
	if err != nil {
		return nil, fmt.Errorf("read profile bundle: %w", err)
	}
	err = visit(".", fs.FileInfoToDirEntry(rootInfo))
	if err != nil {
		return nil, fmt.Errorf("read profile bundle: %w", err)
	}
	digest := hex.EncodeToString(hash.Sum(nil))
	if expectedDigest != "" && digest != expectedDigest {
		return nil, fmt.Errorf("profile bundle digest mismatch: got %s", digest)
	}
	integrity := "unverified"
	if expectedDigest != "" {
		integrity = "verified_against_configured_digest"
	}
	p := &LocalBundleProvider{
		identity: ProfileBundleIdentity{SlicerVersion: version, BundleDigest: digest, Provenance: provenance, Integrity: integrity, RunningSlicerIdentity: "administrator_attested_not_independently_verified"},
		profiles: map[localProfileKey]json.RawMessage{}, templates: map[localProfileKey][]json.RawMessage{}, namedTemplates: map[localProfileKey]json.RawMessage{},
	}
	for _, spec := range []struct{ folder, scope string }{{vendor, "vendor"}, {filamentLibrary, "library"}} {
		manifest, exists := files[spec.folder+".json"]
		if !exists {
			if spec.scope == "vendor" {
				return nil, fmt.Errorf("missing vendor manifest %s.json", vendor)
			}
			manifest = []byte(`{}`)
		}
		if err := p.indexProfileTree(files, spec.folder, spec.scope, manifest); err != nil {
			return nil, err
		}
	}
	return p, nil
}

func (p *LocalBundleProvider) indexProfileTree(files map[string][]byte, folder, scope string, manifest []byte) error {
	object, err := decodeProfileObject(manifest)
	if err != nil {
		return fmt.Errorf("invalid profile manifest %q: %w", folder, err)
	}
	indexedPaths := map[localProfileKey]string{}
	add := func(category, name, filename string) error {
		key := localProfileKey{scope, category, name}
		if existing, ok := indexedPaths[key]; ok {
			if existing != filename {
				return fmt.Errorf("ambiguous %s profile %q", scope, name)
			}
			return nil
		}
		raw, ok := files[filename]
		if !ok {
			return fmt.Errorf("missing %s profile file %q", scope, filename)
		}
		indexedPaths[key] = filename
		p.profiles[key] = raw
		return nil
	}
	for _, category := range []string{"machine", "filament", "process"} {
		if scope == "library" && category != "filament" {
			continue
		}
		var entries []struct {
			Name    string `json:"name"`
			SubPath string `json:"sub_path"`
		}
		if raw := object[category+"_list"]; len(raw) != 0 {
			if err := json.Unmarshal(raw, &entries); err != nil {
				return fmt.Errorf("invalid %s manifest %s list: %w", folder, category, err)
			}
		}
		seenManifest := map[string]bool{}
		for _, entry := range entries {
			if entry.Name == "" || !fs.ValidPath(entry.SubPath) || !strings.HasPrefix(entry.SubPath, category+"/") || !strings.HasSuffix(entry.SubPath, ".json") {
				return fmt.Errorf("invalid %s manifest profile path or name", folder)
			}
			if seenManifest[entry.Name] {
				return fmt.Errorf("duplicate %s manifest profile %q", scope, entry.Name)
			}
			seenManifest[entry.Name] = true
			if err := add(category, entry.Name, path.Join(folder, entry.SubPath)); err != nil {
				return err
			}
		}
		prefix := folder + "/" + category + "/"
		for filename, raw := range files {
			if !strings.HasPrefix(filename, prefix) {
				continue
			}
			base := strings.TrimPrefix(filename, prefix)
			if !strings.HasSuffix(base, ".json") {
				continue
			}
			name := strings.TrimSuffix(path.Base(base), ".json")
			if marker := strings.LastIndex(name, " template "); marker > 0 {
				key := localProfileKey{scope, category, name[:marker]}
				namedKey := localProfileKey{scope, category, name}
				if _, exists := p.namedTemplates[namedKey]; exists {
					return fmt.Errorf("ambiguous %s companion %q", scope, name)
				}
				p.templates[key] = append(p.templates[key], raw)
				p.namedTemplates[namedKey] = raw
				continue
			}
			if strings.Contains(base, "/") {
				continue
			}
			if err := add(category, name, filename); err != nil {
				return err
			}
		}
	}
	return nil
}
