---
name: neil
description: Run Neil's local team of coding agents against a Git repository, follow or inspect a Neil run, and report its result branch or patch. Use when the user asks to delegate a coding task to Neil, run a Neil team, follow a Neil job, or review a Neil result.
---

# Neil

Neil runs a team of coding agents against a local Git repository. The team coordinates through a board, messages, peer review, and a local team `main`. A successful run creates a local result branch in the target repository without checking it out or pushing it.

## Before running

1. Check that `neil` is available on `PATH` with `neil --help`.
2. Use a Git repository with at least one commit. Neil starts from committed `HEAD`; uncommitted changes stay untouched.
3. Write a small `task.md` with a concrete goal, expected behavior, acceptance criteria, and the check/test command. Do not specify agent counts, worker slots, or recruitment instructions. Neil's default prompt tells agents to size the team themselves.
4. Use the user's existing Neil config, or create one with the repository's `neil.pi.example.json` shape. The `agent` array must be a trusted non-interactive coding-agent command for this environment. Set `checks` to the project's real test command. `maxAgents` is optional (default 10) and limits concurrent active agents.

## Run and follow

Foreground:

```sh
neil run /path/to/repo /path/to/task.md /path/to/config.json
```

Capture the printed `Run directory:`, `Branch:`, and `Patch:` paths. If the harness supports background shell jobs, run in the background with a log and tell the user the log path and dashboard URL:

```sh
neil run /path/to/repo /path/to/task.md /path/to/config.json > /tmp/neil-run.log 2>&1 &
neil dashboard /path/to/run-directory
```

The dashboard is a read-only local loopback server. Stop it when no longer needed. In Pi, if the Neil extension is installed, prefer `/neil <prompt>` for a run in the current repository (or `/neil run <repo> <task.md> <config.json>` for explicit files) so you get status notifications.

## Report the result

Read `run.json` in the printed run directory for `status`, `resultBranch`, `patchPath`, and any error.

- On success, report the local result branch and how to review it without checking it out (`git log`, `git diff base..branch`). Mention tests/checks. Do not switch branches, merge, apply a patch, or push unless the user asks.
- On failure, say that no result branch was published, report the recorded error, and point to `shared/team.git` or an explicitly requested patch if you need to recover landed work.

<!-- Managed by `neil install skill`. Local changes may be overwritten on update. -->
