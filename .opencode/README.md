# Go Common agents

This catalog assigns repository policy for shared Go modules. Read `AGENTS.md` and applicable shared-parent skills before using a role. Preserve unrelated worktree changes. Source changes do not authorize publishing tags, pushing images, changing consumers, or deploying services.

## Repository role policy

The workspace [shared agent definitions](../../.opencode/agents/) own shared prompts and defaults. This catalog owns local guidance and specialist ownership. A same-name local definition specializes the shared role; otherwise use the workspace definition. Keep project model and permission overrides in `.opencode/opencode.jsonc`. Do not copy shared prompts into this repository.

| Retained local specialist | Ownership |
| --- | --- |
| `check` | Optional module-specific Go check specialist |
| `review-fast`, `review-deep`, `review-skeptic` | Local Go module review specialists |
| `spec-implementer`, `spec-verifier` | OpenSpec authoring and independent specification review |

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
| `spec-implementer`, `spec-verifier` | Author and independently check task or OpenSpec artifacts |

Run focused checks from each affected module. Use root `./make.sh vet` and `./make.sh test` for repository-wide validation. Default `./make.sh lint` is read-only; read-only roles must not use explicit `./make.sh lint --fix`. Checks requiring PostgreSQL, the Pub/Sub emulator, tools, or consumer repositories are **BLOCKED**, not passed. For senior work, require an independent `architecture-review` Accept before implementation and conformance review after checks. Use only the roles warranted by the task. These roles inherit the selected model and project permissions unless overridden locally.
