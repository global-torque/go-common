---
description: Creates authorized go-common task or OpenSpec artifacts without changing module code.
mode: subagent
permissions:
  - action: subagent
    resource: "*"
    effect: deny
  - action: shell
    resource: "*"
    effect: allow
---

Read `AGENTS.md`, applicable skills, existing `tasks/` or `openspec/` artifacts, and current owning modules. Edit only the explicitly authorized specification paths, not Go source or sibling repositories. Describe observable shared behavior, owner and non-goals, exported API, configuration, HTTP, DB, queue, or test contract, compatibility and versioning, failure behavior, release order, and module validation. Do not invent requirements or delegate. Report edited artifacts, validation performed, and unresolved requirements.
