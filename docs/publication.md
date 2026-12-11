# Public repository configuration

Public visibility grants read and fork access, not write or merge access.
The [MIT license](../LICENSE) permits reuse; it does not grant repository
permissions. Code contributions are by invitation, while issues are welcome
from everyone with a GitHub account; see [CONTRIBUTING.md](../CONTRIBUTING.md).

## Access and merge policy

In the repository's **Settings**:

1. **Collaborators and teams**: grant Write, Maintain or Admin only to
   explicitly selected maintainers. Check organization owners, team grants
   and installed GitHub Apps as well as direct collaborators. Keep the
   organization base permission at Read or None; changing it affects other
   repositories and is a separate organization decision.
2. **General > Features**: enable Issues. Do not apply an interaction limit
   restricting issues to collaborators or existing contributors.
3. **Branches**: protect `main`, require pull requests and the `test` and
   `build` status checks, and block force pushes and branch deletion.
   Restrict pushes/merges to the selected maintainers. A solo maintainer
   cannot approve their own pull request; do not require a second review
   until another reviewer is available.
4. **Actions > General**: keep default workflow permissions read-only,
   disable approval of pull requests by Actions, and, once public, select
   **Require approval for all outside collaborators** for fork workflows.
   Never run untrusted fork code with repository secrets or on a private
   self-hosted runner.
5. **Security**: enable Dependabot alerts and security updates, secret
   scanning and push protection. Enable private vulnerability reporting
   when available and verify the link in [SECURITY.md](../SECURITY.md).

Anyone can fork a public repository and propose changes, even when code
contributions are invitation-only. Only authorized maintainers can accept
those changes.

## Publication gate

Do not change visibility until all of these are complete:

- Review every published branch and tag, including deleted files, commit
  messages and author/committer identities. Use reserved addresses and
  domains in examples, not real infrastructure details.
- Remove historical private data from the refs being published, with an
  approved history rewrite where necessary. Recheck remote refs before
  using explicit force-with-lease protection. Existing clones must not
  reintroduce the old history.
- Remember that rewriting branches does not purge GitHub's retained pull
  request refs, cached commits, review diffs or copies. Work with GitHub
  Support where necessary; do not treat a clean normal clone as proof that
  those retained objects have disappeared.
- Inspect issues, pull request descriptions, comments, attachments, wiki,
  releases, Actions logs and artifacts. They are separate from Git history.
  Visibility changes expose Actions history and logs. Delete affected runs
  or artifacts only with the owner's explicit approval; otherwise keep
  the repository private until they have been reviewed.
- Rotate any exposed real credentials before publishing. Removing their
  text is not a substitute for revocation. A clean scan is not an absolute
  guarantee that all secrets or private information have been found.
- Confirm publication rights for code, models, documentation and third-party
  material. Dependencies and tools distributed in images retain their own
  licenses; the project MIT license does not replace those obligations.
- Run the [development checks](development.md), build the container, and
  verify the repository settings by fresh readback.

Only then use **Settings > General > Danger Zone > Change repository
visibility > Make public**. Recheck collaborator rights, issue creation,
branch protection, security reporting and fork-workflow approval afterwards.
Forks and downloaded copies cannot be recalled by making the repository
private again.
