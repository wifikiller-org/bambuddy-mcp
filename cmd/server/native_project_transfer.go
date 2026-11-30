package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type projectImportBOM struct {
	Name             string   `json:"name"`
	QuantityNeeded   *int     `json:"quantity_needed,omitempty" jsonschema:"Required units, default 1 when omitted"`
	QuantityAcquired int      `json:"quantity_acquired"`
	UnitPrice        *float64 `json:"unit_price,omitempty"`
	SourcingURL      *string  `json:"sourcing_url,omitempty"`
	STLFilename      *string  `json:"stl_filename,omitempty"`
	Remarks          *string  `json:"remarks,omitempty"`
}
type projectImportFolder struct {
	Name  string `json:"name"`
	Files []struct {
		Filename string `json:"filename"`
	} `json:"files,omitempty"`
}
type projectImportUpload struct {
	projectUpload
	FolderDestinations map[string]string `json:"folder_destinations,omitempty" jsonschema:"Map each linked folder name to its parent among the imported folders; use an empty string for a root folder"`
}
type projectImport struct {
	Name               string                `json:"name"`
	Description        *string               `json:"description,omitempty"`
	Color              *string               `json:"color,omitempty"`
	Status             *string               `json:"status,omitempty"`
	TargetCount        *int                  `json:"target_count,omitempty"`
	TargetPartsCount   *int                  `json:"target_parts_count,omitempty"`
	TargetSets         *int                  `json:"target_sets,omitempty"`
	Notes              *string               `json:"notes,omitempty"`
	Tags               *string               `json:"tags,omitempty"`
	DueDate            *string               `json:"due_date,omitempty"`
	Priority           *string               `json:"priority,omitempty"`
	Budget             *float64              `json:"budget,omitempty"`
	BOMItems           []projectImportBOM    `json:"bom_items,omitempty"`
	LinkedFolders      []projectImportFolder `json:"linked_folders,omitempty" jsonschema:"Names of linked folders to create"`
	FolderDestinations map[string]string     `json:"folder_destinations,omitempty" jsonschema:"Map each linked folder name to its parent among the imported folders; use an empty string for a root folder"`
}
type projectExport struct {
	projectID
	Format string `json:"format,omitempty" jsonschema:"json (default) or zip"`
}
type projectFileUpload struct {
	projectFolder
	projectUpload
}
type projectFolderCreate struct {
	projectID
	Name     string `json:"name"`
	ParentID *int   `json:"parent_id,omitempty"`
}

func checkedProjectZIP(data []byte) (map[string][]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("invalid ZIP: %w", err)
	}
	if len(zr.File) == 0 || len(zr.File) > 2000 {
		return nil, fmt.Errorf("ZIP entry count exceeds supported bounds")
	}
	const expansionLimit = 64 << 20
	remaining := int64(expansionLimit)
	members := make(map[string][]byte, len(zr.File))
	seen := make(map[string]bool, len(zr.File))
	for _, file := range zr.File {
		name := strings.TrimSuffix(file.Name, "/")
		parts := strings.Split(name, "/")
		for _, part := range parts {
			if !projectSafeName(part) {
				return nil, fmt.Errorf("unsafe ZIP entry path")
			}
		}
		if seen[name] {
			return nil, fmt.Errorf("duplicate ZIP entry")
		}
		seen[name] = true
		if file.FileInfo().IsDir() {
			continue
		}
		if !file.Mode().IsRegular() || file.UncompressedSize64 > uint64(remaining) {
			return nil, fmt.Errorf("invalid ZIP entry type or expanded size")
		}
		entry, err := file.Open()
		if err != nil {
			return nil, err
		}
		content, err := io.ReadAll(io.LimitReader(entry, remaining+1))
		entry.Close()
		if err != nil || int64(len(content)) > remaining {
			return nil, fmt.Errorf("invalid ZIP entry data or expanded size")
		}
		remaining -= int64(len(content))
		members[name] = content
	}
	return members, nil
}

func projectFileType(name string, data []byte) (string, error) {
	extension := strings.ToLower(path.Ext(name))
	detected := http.DetectContentType(data)
	switch extension {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
		return coverType(name, data)
	case ".3mf":
		members, err := checkedProjectZIP(data)
		if err == nil && len(members["[Content_Types].xml"]) > 0 {
			return "model/3mf", nil
		}
	case ".stl":
		if len(data) >= 84 && uint64(binary.LittleEndian.Uint32(data[80:84]))*50+84 == uint64(len(data)) {
			return "model/stl", nil
		}
		if utf8.Valid(data) && strings.HasPrefix(strings.TrimSpace(string(data)), "solid") && bytes.Contains(data, []byte("endsolid")) {
			return "model/stl", nil
		}
	case ".pdf":
		if detected == "application/pdf" {
			return detected, nil
		}
	case ".md", ".txt", ".obj", ".step", ".stp", ".csv":
		if utf8.Valid(data) && strings.HasPrefix(detected, "text/plain") {
			return detected, nil
		}
	}
	return "", fmt.Errorf("unsupported or invalid project file type")
}

func verifyImportedBOM(ctx context.Context, c *bambuddy.Client, id int, expected []map[string]any) error {
	rows, err := projectRows(ctx, c, nativePath(id)+"/bom")
	if err != nil {
		return err
	}
	if len(rows) != len(expected) {
		return fmt.Errorf("BOM row count differs")
	}
	for i, row := range rows {
		expected[i]["project_id"] = id
		if err = projectMatches(row, expected[i]); err != nil {
			return fmt.Errorf("BOM row %d: %w", i, err)
		}
	}
	return nil
}

func projectImportPayload(in projectImport) (map[string]any, []map[string]any, error) {
	if strings.TrimSpace(in.Name) == "" {
		return nil, nil, fmt.Errorf("name is required")
	}
	if in.Status != nil && !projectStatusValid(*in.Status) {
		return nil, nil, fmt.Errorf("invalid status")
	}
	payload, err := projectPayload(projectFields{Priority: in.Priority, DueDate: in.DueDate}, in)
	if err != nil {
		return nil, nil, err
	}
	wants := make([]map[string]any, 0, len(in.BOMItems))
	for _, item := range in.BOMItems {
		if strings.TrimSpace(item.Name) == "" {
			return nil, nil, fmt.Errorf("BOM name is required")
		}
		expected, err := projectObject(item)
		if err != nil {
			return nil, nil, err
		}
		if item.QuantityNeeded == nil {
			expected["quantity_needed"] = 1
		}
		for _, field := range []string{"unit_price", "sourcing_url", "stl_filename", "remarks"} {
			if _, ok := expected[field]; !ok {
				expected[field] = nil
			}
		}
		wants = append(wants, expected)
	}
	if len(wants) > 0 {
		payload["bom_items"] = wants
	}
	return payload, wants, nil
}

func importNativeProject(ctx context.Context, c *bambuddy.Client, in projectImport, archive map[string][]byte) (any, error) {
	payload, bom, err := projectImportPayload(in)
	if err != nil {
		return nil, err
	}
	order, linked, err := importFolderOrder(in.LinkedFolders, in.FolderDestinations)
	if err != nil {
		return nil, err
	}
	if len(order) > 0 {
		existing, err := projectRows(ctx, c, "/library/folders")
		if err != nil {
			return nil, err
		}
		for _, name := range order {
			if in.FolderDestinations[name] != "" {
				continue
			}
			for _, row := range existing {
				if sameFolder(row["parent_id"], nil) && strings.EqualFold(projectValue[string](row, "name"), name) {
					return nil, fmt.Errorf("root folder name %q already exists", name)
				}
			}
		}
	}
	if archive != nil {
		for _, folder := range in.LinkedFolders {
			for _, file := range folder.Files {
				if _, exists := archive["files/"+folder.Name+"/"+file.Filename]; !projectSafeName(file.Filename) || !exists {
					return nil, fmt.Errorf("ZIP manifest file %q in folder %q is invalid or missing", file.Filename, folder.Name)
				}
			}
		}
	}
	files := map[string]map[string]projectImportFile{}
	for name, data := range archive {
		if name == "project.json" {
			continue
		}
		parts := strings.Split(name, "/")
		if len(parts) == 4 && parts[0] == "files" && linked[parts[1]] && parts[2] == ".thumbnails" {
			continue
		}
		if len(parts) != 3 || parts[0] != "files" || !linked[parts[1]] {
			return nil, fmt.Errorf("invalid ZIP member for project import")
		}
		mediaType, err := projectFileType(parts[2], data)
		if err != nil {
			return nil, fmt.Errorf("ZIP member %q: %w", name, err)
		}
		if files[parts[1]] == nil {
			files[parts[1]] = map[string]projectImportFile{}
		}
		for filename := range files[parts[1]] {
			if strings.EqualFold(filename, parts[2]) {
				return nil, fmt.Errorf("duplicate import filename %q", name)
			}
		}
		files[parts[1]][parts[2]] = projectImportFile{data: data, mediaType: mediaType}
	}
	// The native import endpoint reuses root folders by name and can reassign
	// folders that are invisible to this key. Import metadata only, then
	// create new folders and upload against their freshly verified IDs.
	delete(payload, "linked_folders")
	delete(payload, "folder_destinations")
	var ack projectRecord
	err = c.DecodeJSON(ctx, "POST", projectsPath+"/import", payload, &ack)
	if err != nil {
		return projectEvidence(0, nil, err), nil
	}
	id := projectValue[int](ack, "id")
	got, err := projectGet(ctx, c, id)
	delete(payload, "bom_items")
	if err == nil {
		err = projectMatches(got, payload)
	}
	if err == nil {
		err = verifyImportedBOM(ctx, c, id, bom)
	}
	imported := []importedProjectFolder{}
	ids := map[string]int{}
	if err == nil {
		for _, name := range order {
			var parent *int
			if parentID := ids[in.FolderDestinations[name]]; parentID > 0 {
				parent = &parentID
			}
			folder, folderErr := importProjectFolder(ctx, c, projectFolderCreate{
				projectID: projectID{ProjectID: id}, Name: name, ParentID: parent,
			}, files[name])
			imported = append(imported, folder)
			if folderErr != nil {
				err = fmt.Errorf("import folder %q: %w", name, folderErr)
				break
			}
			ids[name] = folder.ID
		}
	}
	result := projectEvidence(id, got, err)
	if len(imported) > 0 {
		result["imported_folders"] = imported
	}
	return result, nil
}

func importFolderOrder(folders []projectImportFolder, destinations map[string]string) ([]string, map[string]bool, error) {
	linked := make(map[string]bool, len(folders))
	for _, folder := range folders {
		if !projectSafeName(folder.Name) {
			return nil, nil, fmt.Errorf("invalid import folder name %q", folder.Name)
		}
		for name := range linked {
			if strings.EqualFold(name, folder.Name) {
				return nil, nil, fmt.Errorf("duplicate import folder name %q", folder.Name)
			}
		}
		linked[folder.Name] = true
	}
	if len(destinations) != len(linked) {
		return nil, nil, fmt.Errorf("provide one folder_destinations entry for each linked folder")
	}
	var order []string
	visiting := map[string]bool{}
	done := map[string]bool{}
	var visit func(string) error
	visit = func(name string) error {
		if done[name] {
			return nil
		}
		parent, set := destinations[name]
		if !set || !linked[name] {
			return fmt.Errorf("unknown or unmapped import folder %q", name)
		}
		if visiting[name] {
			return fmt.Errorf("cycle in folder_destinations at %q", name)
		}
		visiting[name] = true
		if parent != "" {
			if err := visit(parent); err != nil {
				return err
			}
		}
		done[name] = true
		order = append(order, name)
		return nil
	}
	for _, folder := range folders {
		if err := visit(folder.Name); err != nil {
			return nil, nil, err
		}
	}
	return order, linked, nil
}

type projectImportFile struct {
	data      []byte
	mediaType string
}

type importedProjectFolder struct {
	Name  string         `json:"name"`
	ID    int            `json:"folder_id,omitempty"`
	Files map[string]int `json:"file_ids,omitempty"`
}

func importProjectFolder(ctx context.Context, c *bambuddy.Client, in projectFolderCreate, files map[string]projectImportFile) (importedProjectFolder, error) {
	evidence := importedProjectFolder{Name: in.Name, Files: map[string]int{}}
	if err := writableTarget(ctx, c, in.ParentID); err != nil {
		return evidence, err
	}
	folder, err := createLinkedProjectFolder(ctx, c, in)
	evidence.ID = projectValue[int](folder, "id")
	if err != nil {
		return evidence, err
	}
	for _, filename := range slices.Sorted(maps.Keys(files)) {
		file := files[filename]
		record, err := uploadLinkedProjectFile(ctx, c, in.ProjectID, evidence.ID, filename, file.mediaType, file.data)
		if id := projectValue[int](record, "id"); id > 0 {
			evidence.Files[filename] = id
		}
		if err != nil {
			return evidence, fmt.Errorf("upload %q: %w", filename, err)
		}
	}
	return evidence, nil
}

func registerProjectTransfers(s *mcp.Server, c *bambuddy.Client) {
	registerProjectTool(s, "export_project", "Export native metadata as JSON or linked-folder contents as a verified ZIP up to 64 MiB. Returns an authenticated download path and base64 for ZIPs up to 4 MiB.", true, false, func(ctx context.Context, in projectExport) (any, error) {
		if in.ProjectID < 1 {
			return nil, fmt.Errorf("project_id must be positive")
		}
		route := nativePath(in.ProjectID) + "/export"
		switch in.Format {
		case "", "json":
			return c.JSON(ctx, "GET", route+"?format=json", nil)
		case "zip":
			data, err := nativeProjectZIP(ctx, c, in.ProjectID)
			if err != nil {
				return nil, err
			}
			out := projectBinary(data, projectZipName(in.ProjectID), "application/zip")
			out["authenticated_http_path"] = fmt.Sprintf("%s?sha256=%s", route, out["sha256"])
			return out, nil
		default:
			return nil, fmt.Errorf("format must be json or zip")
		}
	})
	registerProjectTool(s, "import_project", "Import native project metadata, a BOM and optional new linked folders from typed fields.", false, false, func(ctx context.Context, in projectImport) (any, error) {
		return importNativeProject(ctx, c, in, nil)
	})
	registerProjectTool(s, "import_project_file", "Import a native project from JSON or ZIP given as a ChatGPT attachment (16 MiB) or base64 (700 KiB). ZIP imports check names, expansion and file contents.", false, false, func(ctx context.Context, in projectImportUpload) (any, error) {
		data, err := in.decode(ctx, projectAttachmentLimit)
		if err != nil {
			return nil, err
		}
		var members map[string][]byte
		switch strings.ToLower(path.Ext(in.Filename)) {
		case ".json":
		case ".zip":
			members, err = checkedProjectZIP(data)
			if err != nil {
				return nil, err
			}
			data = members["project.json"]
		default:
			return nil, fmt.Errorf("expected a .json or .zip file")
		}
		var project projectImport
		if err = json.Unmarshal(data, &project); err != nil {
			return nil, fmt.Errorf("invalid project JSON: %w", err)
		}
		project.FolderDestinations = in.FolderDestinations
		return importNativeProject(ctx, c, project, members)
	}, projectAttachmentSchema)
	registerProjectTool(s, "upload_project_file", "Upload a validated ChatGPT attachment (16 MiB) or base64 (700 KiB) to an explicitly linked, managed library folder and verify persisted bytes.", false, false, func(ctx context.Context, in projectFileUpload) (any, error) {
		if in.ProjectID < 1 {
			return nil, fmt.Errorf("project_id must be positive")
		}
		data, err := in.decode(ctx, projectAttachmentLimit)
		if err != nil {
			return nil, err
		}
		contentType, err := projectFileType(in.Filename, data)
		if err != nil {
			return nil, err
		}
		folder, err := projectRead(ctx, c, libraryProjectPath("folders", in.FolderID), in.FolderID)
		if err != nil {
			return nil, err
		}
		if projectValue[int](folder, "project_id") != in.ProjectID || projectValue[bool](folder, "is_external") {
			return nil, fmt.Errorf("select a managed folder linked to this exact project")
		}
		if err := checkFilename(ctx, c, in.Filename, &in.FolderID, 0); err != nil {
			return nil, err
		}
		after, err := uploadLinkedProjectFile(ctx, c, in.ProjectID, in.FolderID, in.Filename, contentType, data)
		return projectEvidence(projectValue[int](after, "id"), after, err), nil
	}, projectAttachmentSchema)
	registerProjectTool(s, "create_project_folder", "Create a managed library folder explicitly linked to this native project; reject name collisions under the same parent.", false, false, func(ctx context.Context, in projectFolderCreate) (any, error) {
		if in.ProjectID < 1 || !projectSafeName(in.Name) || in.ParentID != nil && *in.ParentID < 1 {
			return nil, fmt.Errorf("invalid project, parent or folder name")
		}
		if _, err := projectGet(ctx, c, in.ProjectID); err != nil {
			return nil, err
		}
		if err := writableTarget(ctx, c, in.ParentID); err != nil {
			return nil, err
		}
		id, err := matchingFolder(ctx, c, FolderCreate{Name: in.Name, ParentID: in.ParentID})
		if err != nil {
			return nil, err
		}
		if id != 0 {
			record, err := projectRead(ctx, c, libraryProjectPath("folders", id), id)
			if err != nil {
				return nil, err
			}
			if err := projectMatches(record, map[string]any{"name": in.Name, "project_id": in.ProjectID, "parent_id": in.ParentID, "is_external": false}); err != nil {
				return nil, fmt.Errorf("existing sibling folder %d: %w", id, err)
			}
			return projectEvidence(id, record, nil), nil
		}
		after, err := createLinkedProjectFolder(ctx, c, in)
		return projectEvidence(projectValue[int](after, "id"), after, err), nil
	})
}

func createLinkedProjectFolder(ctx context.Context, c *bambuddy.Client, in projectFolderCreate) (projectRecord, error) {
	var ack projectRecord
	if err := c.DecodeJSON(ctx, "POST", "/library/folders", in, &ack); err != nil {
		return nil, err
	}
	id := projectValue[int](ack, "id")
	after, err := projectRead(ctx, c, libraryProjectPath("folders", id), id)
	if err != nil {
		return ack, fmt.Errorf("folder %d readback: %w", id, err)
	}
	return after, projectMatches(after, map[string]any{"name": in.Name, "project_id": in.ProjectID, "parent_id": in.ParentID, "is_external": false})
}

func uploadLinkedProjectFile(ctx context.Context, c *bambuddy.Client, project, folder int, filename, contentType string, data []byte) (projectRecord, error) {
	var ack projectRecord
	if err := c.Multipart(ctx, fmt.Sprintf("/library/files?folder_id=%d", folder), filename, contentType, data, &ack); err != nil {
		return nil, err
	}
	id := projectValue[int](ack, "id")
	after, err := projectFileRead(ctx, c, projectFile{projectID: projectID{ProjectID: project}, FileID: id})
	if err != nil {
		return ack, fmt.Errorf("file %d readback: %w", id, err)
	}
	if err = projectMatches(after, map[string]any{"filename": filename, "folder_id": folder}); err != nil {
		return after, err
	}
	downloaded, err := c.DownloadLimited(ctx, id, int64(len(data)))
	if err == nil && !bytes.Equal(downloaded, data) {
		err = fmt.Errorf("uploaded file bytes differ")
	}
	return after, err
}
