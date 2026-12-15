# BamBuddy MCP 0.12.0 acceptance procedure

## Release summary

Manage native BamBuddy projects, metadata, covers, library links, existing
print archives, BOM and templates. Create a project with `create_project`,
edit fields with `update_project`, then attach a cover with `set_project_cover`.
Link a managed folder containing the version's 3MF files, associate existing
archives with `add_project_print`, and use `export_project` for JSON or ZIP.
Check for `state:verified` after every mutation.

The release registers 94 tools. `get_server_info` lists the live catalog and
reports project read probes. See the [API coverage and examples](../native-project-api.md).

## Before authorizing writes

1. Review and merge the feature PR. Wait for the main-branch GHCR image and
   deploy the reviewed commit tag through the existing Portainer stack.
2. Refresh discovery and the tool inventory for the existing ChatGPT MCP
   connector. Run `get_server_info`. Record MCP `0.12.0`, BamBuddy
   `1.3.2` (or record and review any different upstream version), project
   list/detail probe states and the complete runtime inventory. Compare
   the 94 registered MCP tool names with the actual ChatGPT connector
   catalog. Resolve any missing or stale entries before proceeding.
3. Capture the installed BamBuddy OpenAPI from `/openapi.json` using the
   operator's existing approved network access. Compare the relevant
   routes to the [coverage matrix](../native-project-api.md). The MCP server's
   read probes do not verify write permissions.
4. List existing projects with all pages and record their exact IDs and
   names. Use local notes to store the ID/name snapshot and select a
   known safe unlinked library test file and, if available, a specifically
   designated unassigned test archive. Capture their IDs, project links
   and file checksum or historical run details as applicable. Avoid
   recording credentials, attachment URLs or raw sensitive project data.
5. Search for the exact name
   `BamBuddy-MCP_Projektverwaltung_Funktionstest`. Abort if any existing
   project has that name, if IDs are ambiguous, or if the snapshot is
   incomplete. Treat every project outside the designated test fixture
   as read-only throughout this check.
6. Obtain explicit authorization for the production writes below. Confirm
   the name, existing test file ID, optional archive ID and any disposable
   managed test folder. None of the designated fixtures may already be
   linked to another project.

## Authorized production CRUD

Stop on any failed, ambiguous or unverified readback. Never retry a failed
or uncertain write automatically. Record the returned ID and observed state
and ask the operator to reconcile partial state before continuing. A known
404 during the final absence check is the expected result.

1. **Create.** Create exactly `BamBuddy-MCP_Projektverwaltung_Funktionstest`
   and record the numeric ID from the verified result. Fetch the complete
   project with `get_project` to establish the baseline.
2. **Patch.** Rename the fixture to
   `BamBuddy-MCP_Projektverwaltung_Funktionstest – Titelprüfung`. Read
   back the exact value. Restore the exact starting name and verify it.
   There is no standalone short-description field in 1.3.2. Set
   `description` to a multiline string with umlauts and Markdown, and
   `notes` to multiline text or HTML. Independently verify both.
3. **Remaining fields.** Set and verify color, tags, a due date, priority,
   status (including archiving and restoring to active), budget, URL,
   targets for plates, parts and copies per file. Clear selected optional
   fields using null or `clear_fields` and verify each result and the
   values that were omitted. Exercise parent updates only in the isolated
   release test because this productive procedure uses a single project.
4. **Cover.** With an identifiable small PNG, call `set_project_cover`
   using the ChatGPT attachment parameter. Record connector behavior and
   MIME, size and SHA-256 from `get_project_cover`. Check the detail
   reference, then replace it with a different PNG and verify the new
   reference and bytes. The images become the single cover in turn.
   Gallery upload, image captions, ordering and a separate thumbnail
   are unsupported in 1.3.2. If the connector omits attachment parameters,
   record the failure and verify the base64 tool transport separately
   only after checking there was no mutation.
5. **Files.** Directly associate the approved existing test file by ID.
   Verify with `get_project_file` and scan `list_project_files` with
   `scope:direct`. To test a nonempty ZIP, optionally link an explicitly
   approved disposable folder containing a test 3MF, STL or document.
   Verify the folder ID and the list with `scope:folder`. A folder link
   includes any direct files inside the folder in the native export.
6. **Archive.** If an approved unassigned test archive exists, associate
   its ID. Verify `list_project_prints`, `get_project_print_runs`,
   relevant metrics and project stats. Record skipped if no safe
   archive is available. All calls concern existing history.
7. **BOM and timeline.** Create one disposable BOM row with a name,
   quantity, price, remarks and sourcing URL. Read it, update acquired
   quantity and clear a nullable field. Verify and delete it by its
   exact item ID, then list the BOM again. Read the project timeline
   and file progress. Templates and import create additional projects
   and are covered by the isolated release tests.
8. **Export.** Obtain JSON and ZIP. Check JSON project name, metadata,
   BOM and linked-folder fields against BamBuddy. For ZIP, compare the
   byte count and SHA-256 with the downloaded bytes, test archive
   integrity, parse `project.json` and validate any included fixture
   files against the known originals. Direct-only files, cover and
   print history are omitted by the upstream exporter.
9. **Detach.** Remove archive membership when tested and re-read the
   archive and available runs. Remove the direct file membership and
   re-read the original file metadata and checksum. Detach the optional
   test folder if used and verify its original contents. Existing
   test files, folders and records must still exist.
10. **Remove cover and project.** Remove the cover using its exact
    current generated filename. Verify the null cover reference and
    re-read all project metadata. Before calling `delete_project` with
    `confirm:true`, verify the ID and exact restored fixture name. On
    success, fetch that ID again and require a 404, then list all projects
    and confirm the fixture is absent.
11. **Compare.** Compare the final list and approved file/history
    observations against the original snapshot. Investigate other
    changes before declaring the test passed.

## Test report

Record the following alongside the result of each step.

| Record | Evidence |
|---|---|
| Deployment | Date/time, PR and merge commit, image digest, MCP and BamBuddy versions |
| Catalog | Runtime count, ChatGPT count, tool-name difference and project read probe states |
| Authorization | Operator, time, exact project name and approved preflight fixture IDs |
| Steps | Tool and IDs, verified/unverified state, relevant field or hash evidence, pass/fail/skip and reason |
| Cleanup | Final project 404, snapshots showing preserved original library and archives, any partial state |
| Client transport | Attachment handling, base64 handling and HTTP ZIP checksum where used |

The local test `TestNativeProjectsReleaseContainer` runs against a disposable
loopback container with its own empty database. It also covers templates and
import. Its fixture writes are separate from the procedure above. Run it by
setting `BAMBUDDY_LOCAL_PROJECT_TEST_URL=http://127.0.0.1:<port>` and running
`go test ./cmd/server -run '^TestNativeProjectsReleaseContainer$' -count=1`.
