# Slice journal recovery

[Back to the project](../README.md) · [Deployment](deployment.md) ·
[MCP tools](mcp-tools.md)

The persistent slice journal prevents overlapping work and preserves
submission and file-placement state across restarts. A stale job ID can block
new slices, but a missing job response alone does not establish that it is
safe to discard the journal entry. BamBuddy may be temporarily unavailable,
may not expose the job to this API key, or may have reused an ID.

## Preview

Call `recover_slice_journal` with no arguments (or `confirm: false`). The
read-only preview reports the journal state and SHA-256, active job ID and
creation time, BamBuddy reachability, job status and identity, source-file
readback, possible result files, pending placement, uncertain submission,
available backups and recommended actions. It does not update the journal or
library.

An orphan is eligible for explicit recovery only when all checks establish
that:

- The journal decodes and identifies the active library-file slice request.
- The exact job endpoint returns HTTP 404. Any network, authentication,
  authorization or server error is inconclusive.
- The source file is still readable and its identity can be checked.
- No possible slice result is found in any visible library folder. Because
  BamBuddy file listings omit slice provenance, every listed file is read back
  by exact ID; any failed readback blocks recovery. Results from the same
  source created before the journaled job are reported but not attributed to
  it. An absent journal is normal before the first slice and needs no recovery.
- No uncertain submission or possibly-started placement is recorded.

Previews list at most 20 backups, choosing the newest recovery backups by
modification time and always reserving one slot for the rolling `.bak`.
They also discover manual `slice-jobs.json.bak-YYYYMMDD-HHMMSS` files in the
same state directory. Candidates must be regular files (no symlinks), stay
below 8 MiB and contain valid slice-journal JSON with the required fields.
Names, timestamps, SHA-256 values and active historical job IDs are reported;
unknown formats, unreadable files and oversized files are excluded from
automatic restoration and distinguishable by state and error.

The preview still labels a 404 as `not_found_or_not_visible`; it cannot
prove that BamBuddy has no hidden or expired record. Human review is required.
Running, queued, completed, failed-but-unreconciled, identity-mismatched or
otherwise ambiguous jobs remain blocked. If a result file or started move is
reported, inspect and reconcile that exact file/job through the normal
readback and placement workflow. Recovery never deletes files or submits a
slice.

## Confirm a previewed orphan

After reviewing the preview, call the tool with the exact returned journal
hash:

```json
{
  "confirm": true,
  "expected_journal_sha256": "<journal_sha256 from the preview>"
}
```

The server serializes recovery against slice submissions, re-reads the
journal, requires the hash to remain unchanged, preserves a verified backup,
and atomically clears only the orphan's active job, creation time, validation
and placement fields. It preserves `last_placement` and unrelated journal
state. The write preserves the journal file's owner and permissions and is
verified by an independent readback before the in-memory slice gate is
updated. A changed hash, active job, uncertain submission, possible result,
started move or failed readback stops the operation.

The result includes the backup filename and the new journal hash. If the
write or readback outcome is uncertain, do not retry automatically; inspect
the current journal and the preserved backup first.

## Restore a valid backup

If the journal is corrupt, preview it and select exactly one backup whose
state and hash you have reviewed. Restore using both hashes:

```json
{
  "confirm": true,
  "expected_journal_sha256": "<current journal_sha256 from the preview>",
  "restore_backup_sha256": "<selected valid backup SHA-256>"
}
```

The current journal is backed up before restoration, and the restored bytes
are read back and decoded. This restores the saved state; it does not declare
any restored job complete or absent. Inspect that exact job before submitting
another slice. A backup hash must identify exactly one valid backup.
A valid journal or backup must contain non-null `active_job_id` and
`uncertain_submission` fields. `null`, `{}` and unrelated JSON objects carry no
evidence about unresolved work and are reported as invalid.

## Blocked slice errors and startup behavior

Blocked submissions return structured `error_code`, `blocking_job_id`,
`blocking_reason`, `journal_state`, `recommended_next_action`,
`recovery_available` and `manual_confirmation_required` details. When an
active journal job is missing or unavailable, the error points the client to
the read-only recovery preview rather than silently clearing state.

There is no automatic recovery at startup or before a slice submission.
Ambiguous network responses, 404 visibility limitations, ID reuse and
pending file operations require operator review. Keep a single writer to the
journal; multi-replica coordination is not provided.
