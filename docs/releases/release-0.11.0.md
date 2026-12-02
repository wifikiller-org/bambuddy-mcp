# MCP 0.11.0 release and acceptance

0.11.0 adds six tools for instance inspection, transformation preview and
editing, plate layout preview and editing, and geometric validation. Four
existing process-preview and patch tools accept more typed values. The total
is 59 tools. 3MF archive writes follow the preview, source SHA-256, distinct
versioned copy and verified readback workflow.

## Release order

Merge the 0.10.x fix and complete its acceptance first. Then merge the
process allowlists, instance transforms, plate management and release PRs
in stack order. After a squash merge, retarget the next PR to main and
verify its diff before merging. The main workflow publishes
`ghcr.io/wifikiller-org/bambuddy-mcp:<main-commit-sha>`. Verify the workflow
and image digest, then redeploy the same Portainer stack with the commit
tag. Preserve the existing key, bearer and persistent slice journal mount.
Refresh the client/tool cache and confirm version 0.11.0 and all 59 tools
through `get_server_info` and the client tool list.

## Test-folder acceptance

1. Under the existing test project folder 5, create or reuse an exact-name
   version folder for 0.11 acceptance. Import only synthetic or existing
   test 3MFs. Record source IDs and exported SHA-256 values.
2. Inspect a multi-instance test project. Compare object IDs, instance IDs,
   XY/Z, plate-relative positions and bounding boxes with Bambu Studio.
   Preview a translation and rotation, save a distinct version, read it
   back, and open it in Studio. Confirm the original SHA-256 and unaffected
   instance positions are unchanged and filament and paint data survive.
3. Preview and save an add, a rename and an instance move using separate
   copies. Check a multi-plate case where the grid column count changes.
   Verify assignments, local coordinates, unchanged plate settings and
   regenerated previews after slicing. Confirm a stale preview hash and a
   duplicate destination name are rejected.
4. Run geometry validation on cases with supported and unknown inputs.
   Compare build-height and bed-boundary breaches, exclusion rectangles,
   close or overlapping bounding boxes and available wipe-tower footprint
   evidence. Actual intersections and toolpath clearance remain unknown.
5. Test typed global support settings, tree support styles, first-layer and
   infill speeds, plus a supported object override. Verify stored metadata.
   Where the project matches the selected printer, use the existing
   embedded-settings slice mode to verify effective edited process values.
   Test spool-aware slicing separately with A1/PETG and configured nozzle
   profiles for 0.4 and 0.2 mm as available. Confirm resolved references,
   output identity, placements, report and plate/layer previews using the
   [0.10.1 acceptance procedure](release-0.10.1.md).
6. Record the PR merge commits, production image digest, source and result
   hashes, exact job IDs and validation output. Keep all writes in the test
   version folders and limit the exercise to file preparation and slicing.

## Scope and follow-ups

- Instance writes support orthogonal, non-mirrored build transforms.
  Multi-plate moves require ordered Bambu plate records, resolved instances
  and a rectangular embedded bed. Mesh collision and unsupported geometry
  checks are reported as unknown.
- Multi-entry speed and acceleration vectors need axis-aware edit input.
- Instance duplication, empty plate removal and automatic arrangement are
  follow-up tasks.
- Local filament-profile API-key imports and inventory-only write access to
  AMS assignments still depend on the documented upstream API changes.
