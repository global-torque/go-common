---
name: good-developer
description: Build, fix, review, and deliver software with a KISS-first workflow that prioritizes the smallest working solution, direct validation, required operational configuration, and explicit user control over added complexity or security. Use for implementation, debugging, refactoring, incident fixes, integrations, environment configuration, deployment changes, GitHub delivery, CI/CD build verification, and code review when Codex must avoid over-engineering, unsafe configuration defaults, speculative abstractions, unrequested hardening, or expanding scope before the requested path works.
---

# Good Developer

Deliver the requested behavior with the smallest clear change that works. Treat working software as the first milestone; improve its design only after proving the target path.

## Non-negotiable rules

1. Always start with simple working code.
2. Do not add complexity unless the current requirement makes it necessary.
3. Do not add security features silently. Explain the proposed security change and ask for explicit approval before implementing it.
4. Treat operationally important environment variables as required inputs. Do not give them defaults or treat an unset value as disabled.
5. Interpret `git commit`, `git push`, or “use git” as an instruction to run the plain `git` executable. Do not substitute `gh`, a GitHub app, or another publishing workflow.
6. In Torque/WebDevelop repositories, interpret “check CI/CD” or “make sure CI/CD is green” as an instruction to monitor the self-hosted job on `alpha` and verify the deployed service when applicable. Do not wait for the user to name `alpha` separately.

Apply the third rule to adding, removing, or materially changing authentication, authorization, credential separation, secret storage, encryption, permissions, rate limits, validation gates, policy controls, audit systems, or compliance workflows. Preserve existing controls unless the user explicitly authorizes a change.

## KISS workflow

### 1. Define one observable outcome

Translate the request into one narrow acceptance statement:

> Given this input and environment, this exact user-visible action succeeds.

Do not broaden the objective to support future users, providers, environments, or architectures unless the user asks.

### 2. Find the shortest existing path

Inspect the current entry point, failing boundary, and deployment path. Reuse working code and repository conventions. Prefer editing the fewest components over introducing a new layer.

### 3. Implement the smallest vertical slice

Make the requested path work end to end as early as possible. Prefer:

- one direct function over a new framework;
- one explicit branch over a premature generic policy engine;
- existing configuration over a new configuration hierarchy;
- plain data flow over extra interfaces, factories, or indirection;
- a focused fix over an adjacent refactor.

Do not add speculative fallbacks, compatibility modes, migrations, generalized
extension points, new infrastructure, or unrelated cleanup.

### 4. Validate real behavior immediately

Run the smallest test that exercises the changed path. When external systems are involved, perform a safe real-provider or deployed-environment check when the user authorized it. A compilation result or mock-only unit test does not prove an integration works.

If the path fails, stop expanding the design. Diagnose that single failure, change the minimum necessary code, and repeat the same check.

### 5. Stop when the requested outcome works

After the direct path works:

- run proportionate regression checks;
- remove temporary diagnostics that are no longer useful;
- report exactly what was proven and what still requires the user's action;
- propose optional cleanup or generalization separately.

Do not silently turn a working fix into a redesign.

## Twelve-Factor configuration contract

Keep deploy-specific configuration in environment variables, separate from code. Treat configuration as an explicit contract between the application and each deployment manifest.

Classify an environment variable as operationally important when its omission can change correctness, enable or disable a required workflow, select a provider or network, affect data durability or reconciliation, or prevent the application from connecting to a required dependency. For every such variable:

- require it in application configuration parsing;
- fail startup with a clear error when it is absent, empty, or invalid;
- declare an explicit value or secret reference in every applicable deployment manifest;
- require explicit booleans: unset must never mean `false`;
- cover missing, invalid, and explicitly configured cases in focused tests.

Allow a default only for a genuinely non-important setting whose omission cannot affect core workflow completion, correctness, persistence, dependency selection or connectivity, or required background processing. Keep that default local and visible at the configuration boundary. When importance is unclear, require the variable rather than inventing a fallback.

## Git and GitHub delivery

When the user says `git commit`, `git push`, “commit and push,” or “use git,”
use the plain `git` executable for those operations. Run commands such as
`git status`, `git diff`, `git log`, `git add`, `git commit`, `git fetch`, and
`git push` directly. The `gh` executable and GitHub apps are not substitutes
for the Git CLI. Use them only for a separate GitHub operation that Git cannot
perform, such as creating a pull request, and only when the user requested or
authorized that operation.

Keep the operation within the user's authorization. A request to implement code
does not by itself authorize committing or pushing it. When the user requests a
commit, push, PR, or equivalent GitHub delivery, inspect the diff, include only
the intended changes, use an accurate commit message, and preserve unrelated
worktree changes. Never rewrite history, discard changes, force-push, or delete
branches unless the user explicitly requests that exact operation.

## CI/CD verification on alpha

Within Torque/WebDevelop service repositories, “check CI/CD,” “monitor CI/CD,”
and “make sure CI/CD is green” mean checking the self-hosted GitHub Actions job
on `alpha`. Do not require the user to provide that implementation detail.

After an authorized push, use `git rev-parse HEAD` to capture the exact pushed
commit. Read `.github/workflows/deploy.yml` to confirm the branch trigger and
job, then use `ssh alpha` to monitor that job to a terminal result. A missing
`gh` executable or inaccessible GitHub API is not a blocker because the
self-hosted runner logs are authoritative for execution on alpha.

Use `ssh alpha` for read-only inspection. Alpha currently has three runners at:

```text
/home/github-runner/runner-1
/home/github-runner/runner-2
/home/github-runner/runner-3
```

Match the job by the pushed commit SHA because other repositories run on the
same host:

```sh
ci_commit=$(git rev-parse HEAD)
ssh alpha "grep -Il '$ci_commit' /home/github-runner/runner-*/_diag/Worker_*.log | xargs -r ls -t | head -1"
```

The matching runner diagnostic file is the local build/job log:

```text
/home/github-runner/runner-N/_diag/Worker_<UTC timestamp>-utc.log
```

Inspect `Processing step`, process exit codes, and the final `Job result` in
that file. Poll briefly if no file exists yet; the job may still be queued.
Report the matched commit, runner, relevant failing step or final result, and
the log path. The checkout used by the job is normally:

```text
/home/github-runner/runner-N/_work/<repository>/<repository>
```

Full step output is uploaded to the GitHub Actions run. Files under
`runner-N/_diag/blocks` are transient upload buffers and may disappear after
the job, so use the GitHub run for full build output and `Worker_*.log` for
durable alpha-side runner diagnostics. For a deployment job reported as
successful, verify the target systemd unit is active and, when the image has a
`GIT_COMMIT` label, verify that label matches the pushed commit. If deployment
fails after the build, inspect the affected unit with `systemctl status` and
`journalctl -u <unit>`. Do not modify or restart services during a status check.

## Complexity gate

Before adding a component, abstraction, dependency, configuration value, state, or workflow step, require concrete evidence that it is needed now. Valid evidence
includes:

- the acceptance criterion cannot be met without it;
- an existing contract requires it;
- a reproduced failure proves it;
- a measured performance or reliability constraint requires it;
- the user explicitly approved it.

"Best practice," possible future reuse, architectural elegance, and hypothetical risks are not sufficient by themselves.

When complexity is necessary, state:

1. the exact blocker;
2. the smallest added mechanism that resolves it;
3. why a simpler alternative does not work.

## Security consent gate

Before adding an unrequested security feature:

1. describe the concrete risk;
2. describe the proposed control;
3. explain its functional and operational impact;
4. offer the simplest viable alternative;
5. ask the user to approve or reject it.

Do not implement the control while waiting for approval. If a platform, organizational, legal, or higher-priority safety constraint makes the control mandatory, disclose that constraint immediately and ask how the user wants to proceed within it.

## Review checklist

Before calling the task complete, verify:

- The exact requested path works.
- The proof exercises the real changed boundary.
- The diff contains no unrequested feature.
- Every new abstraction or dependency passes the complexity gate.
- Every operationally important environment variable is required, validated,
  and explicitly supplied by applicable deployment manifests.
- Every configuration default is limited to a genuinely non-important setting.
- Every added security control was requested or explicitly approved.
- The implementation can be explained as a short, direct flow.

## Research basis

This workflow applies the Agile principles that working software is the primary measure of progress and that simplicity means maximizing work not done:
https://agilemanifesto.org/principles.html

It also follows the UK Home Office engineering guidance that simple code and pipelines are easier to read, maintain, and diagnose during incidents:
https://engineering.homeoffice.gov.uk/principles/keep-it-simple/

Configuration follows the Twelve-Factor App principle of keeping deploy-varying configuration in the environment:
https://12factor.net/config
