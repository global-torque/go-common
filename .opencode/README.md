# Go Common agents

This catalog assigns repository policy for shared Go modules. Read `AGENTS.md` and applicable shared-parent skills before using a role. Preserve unrelated worktree changes. Source changes do not authorize publishing tags, pushing images, changing consumers, or deploying services.

## Repository role policy

The workspace [shared agent definitions](../../.opencode/agents/) are the only prompt definitions. This catalog documents their use for this repository. Keep project model and permission overrides in `.opencode/opencode.jsonc`; do not add application-local prompt files or copy shared prompts.

Repository-specific module and testing procedures remain in `AGENTS.md`. Project-specific agent settings belong in `.opencode/opencode.jsonc`, not local prompt files.

| Role | Use |
| --- | --- |
| `scout` | Read-only discovery of modules, APIs, dependencies, tests, and consumers |
| `architecture`, `architecture-review` | Proposal and independent review for complex shared contracts |
| `implementor-junior`, `implementor-middle` | Narrow one-module or coupled multi-module implementation |
| `implementor-senior`, `implementor-very-senior` | Complex or authorized cross-repository work after independent design acceptance |
| `golang-check` | Canonical Go source checks assigned by `AGENTS.md` |
| `devops-check` | CI, Docker, and publication-wiring checks |
| `review`, `review-fast`, `review-deep`, `review-skeptic`, `review-consensus` | Independent source review and finding reconciliation |
| `test-value-review` | Check regression value of added tests |
| `fix-review`, `fix-architect`, `fixer`, `verify` | Triage, approve, apply, and verify review remediation |
| [spec-implementer](../../.opencode/agents/spec-implementer.md) | Author authorized Markdown tasks and OpenSpec artifacts |
| `spec-verifier` | Independently check OpenSpec artifacts |

Run focused checks from each affected module. Use root `./make.sh vet` and `./make.sh test` for repository-wide validation. Default `./make.sh lint` is read-only; read-only roles must not use explicit `./make.sh lint --fix`. Checks requiring PostgreSQL, the Pub/Sub emulator, tools, or consumer repositories are **BLOCKED**, not passed. For senior work, require an independent `architecture-review` Accept before implementation and conformance review after checks. Use only the roles warranted by the task. These roles inherit the selected model and project permissions unless overridden locally.

For Pub/Sub transaction changes, verify the [transaction guide](../queue/readme.md#transactions), its pull and push links, and the [DB scope guide](../db/readme.md#transaction-scopes) against the implemented API and relevant pinned versions.
