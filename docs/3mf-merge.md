# Merge editable 3MF projects

Use `preview_merge_3mf_projects` with two to eight explicit inputs. Each
`source_id` belongs to the namespace selected by `source_type`: `library`,
`archive`, or `archive_source`. The latter requires a stored source attachment;
it never silently falls back to the sliced archive. Use a managed version folder
and a new `.3mf` file name. Keep experiments in the separate test folder tree.

```json
{
  "sources": [
    {"source_type":"library","source_id":12,"selection":{"plates":[1]}},
    {"source_type":"archive","source_id":31,"selection":{"instances":[{"object_id":4,"instance_id":0}]}}
  ],
  "target_plates": [
    {"source":1,"source_plate_id":1,"target_plate_id":1,"name":"Base"}
  ],
  "folder_id":27,
  "filename":"assembly.3mf"
}
```

IDs in this example are illustrative. Plate and source indices are one-based;
instance indices are zero-based and scoped to a source object. Selection is a
union of the supplied plate, object and instance selectors; an object selects
all of its instances. Omit selection to retain the whole source. Unmapped
plates remain separate; assigning the same target explicitly is the only way
to combine source plates. The merge does not rearrange objects. Bounding-box
checks are not mesh intersection or toolpath checks.

Review `state`, `merge` and `destination`. If `state` is `ready`, send the
same request to `merge_3mf_projects` with `expected_source_sha256` (ordered
hashes from `sources`) and `expected_result_sha256` (from `result_sha256`).
The save rechecks source bytes and destination, then independently reads back
the new file's identity, folder, name and bytes. Do not repeat an uncertain
write. Inspect the destination first. The upstream Library API does not
provide an atomic cross-client name reservation.

## Settings and package limits

Recorded global settings are compared from the projects rather than inferred
from a profile name. Existing object and part settings are retained; differing
global values are not automatically localized. Compatible filament tables
can be reordered when complete recorded rows match unambiguously. Equal
material names or colors alone are not a match. Distinct, disjoint or
unequal-width filament tables are not synthesized.
Global support and support-interface assignments must still refer to the
same filament after reordering; position `0` remains automatic.

For supported process keys only, `process_resolutions` accepts entries of the
form `{"key":"wall_loops","source":1}`. This deliberately applies the selected
recorded value globally; it is **not** a lossless resolution. Conflicts in the
printer, nozzle, build volume and unresolved profiles or metadata block the
merge. In particular, split different nozzle sizes into separate projects.

Supported packages retain editable meshes and components, painting, modifiers,
scoped settings, plate-local transforms and supported filament sequence and
positional metadata. The preview identifies removed slice artifacts, stale
derived plate previews, excluded objects and remapped resources. Unrecognized
members and unsupported model structures, including ambiguous native mesh IDs
within a source or explicit mesh sharing aliases, block the merge. No STL is
used. The package preflight does not run Bambu Studio or certify matching G-code.

## Native links and photos

Add `project_id` to associate the read-back file with an existing project; add
`link_archive_ids` for exact successful print archives. This uses existing
native associations, not copies or history edits. The upload and links are
not transactional; a link failure after upload identifies the saved file.

The [versioned project API matrix](native-project-api.md) documents a single
replaceable project cover and ordinary image file uploads. A finish photo can
be retrieved with `get_archive_image`; setting it as cover is a separate
explicit `set_project_cover` write. A linked Library folder can hold multiple
image files, but these are not a native gallery, per-part photo assignments,
or deduplicated photo records. The
[BamBuddy 1.4.0 routes](https://github.com/maziggy/bambuddy/blob/v1.4.0/backend/app/api/routes/projects.py)
retain those limits. Native project export does
not round-trip covers, raw print history or attachment metadata; only the
documented linked-folder contents and their supported thumbnail data follow
the Library export path. No new photo endpoint or automatic photo transfer
is part of either merge tool.
