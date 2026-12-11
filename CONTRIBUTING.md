# Contributing

## Issues are welcome

Anyone with a GitHub account may report bugs or request features. Search
existing issues first and include the MCP version, BamBuddy version, client,
expected behavior and a minimal reproduction with synthetic data.

Never attach API keys, bearer tokens, camera credentials, private hostnames,
LAN addresses, personal information or proprietary 3MF files. Redact logs
and inspect archives and screenshots before uploading. Report security
vulnerabilities privately; see [SECURITY.md](SECURITY.md).

## Code contributions are by invitation

Maintainers decide who receives write or merge access. Opening an issue,
forking the repository or submitting a pull request grants no such access.
Please discuss a proposal in an issue and wait for an invitation before
working on a pull request. Unsolicited pull requests may be closed.

Invited contributors should follow the [development guide](docs/development.md),
use fixtures and mock servers, and keep changes focused. Do not contact a
production printer or BamBuddy deployment in automated tests.

Starting, stopping, cancelling, pausing, resuming or queueing prints,
filament load/unload and printer calibration remain outside this MCP
server's scope, including indirect mechanisms.

By submitting a contribution, you confirm that you have the right to publish
it under this repository's [MIT license](LICENSE). Third-party code and
dependencies retain their own licenses and attribution requirements.
