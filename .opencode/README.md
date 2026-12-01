# go-common agents

Project-local OpenCode subagents for shared Go module work. Start a new session
or reload agent discovery after editing these files. The primary agent owns
scope, requirements, delegation, acceptance, and final reporting. These roles
are leaves and do not launch other agents. Read `AGENTS.md` and applicable
skills before using a role. Preserve unrelated worktree changes. Source changes
do not authorize publishing tags, pushing images, changing consumers, or
deploying services.

| Role | Use |
| --- | --- |
| `scout` | Read-only discovery of modules, APIs, dependencies, tests, and consumers |
| `architecture`, `architecture-review` | Proposal and independent review for complex shared contracts |
| `implementor-junior`, `implementor-middle` | Narrow one-module or coupled multi-module implementation |
| `implementor-senior`, `implementor-very-senior` | Complex or authorized cross-repository work after independent design acceptance |
| `check`, `devops-check` | Module checks and CI/Docker/publication-wiring verification |
| `review`, `review-fast`, `review-deep`, `review-skeptic`, `review-consensus` | Independent source review and finding reconciliation |
| `test-value-review` | Check regression value of added tests |
| `fix-review`, `fix-architect`, `fixer`, `verify` | Triage, approve, apply, and verify review remediation |
| `spec-implementer`, `spec-verifier` | Author and independently check task or OpenSpec artifacts |

Run focused checks from each affected module. Use root `./make.sh vet` and
`./make.sh test` for repository-wide validation. Default `./make.sh lint` is
read-only; read-only roles must not use explicit `./make.sh lint --fix`. Checks requiring PostgreSQL, the
Pub/Sub emulator, tools, or consumer repositories are **BLOCKED**, not passed.
For senior work, require an independent `architecture-review` Accept before
implementation and conformance review after checks. Use only the roles warranted
by the task. These roles inherit the selected model and project permissions
unless overridden locally.
