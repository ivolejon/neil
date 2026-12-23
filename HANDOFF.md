# Handoff

Team Runner is a local, harness-agnostic prototype for ordinary coding tasks. It uses Node.js and Git only. Each role runs a configurable non-interactive CLI command in its own temporary checkout: implementation and test planning run in parallel, then a separate reviewer receives the patch and notes. No automatic push, merge, or patch application.

## Resume on another computer

Install Node.js 20+ and Git on macOS or Linux. Copy `team-runner.bundle` to the new computer, then run:

```sh
mkdir -p ~/development
cd ~/development
git clone /path/to/team-runner.bundle team-runner
cd team-runner
npm test
```

The bundle contains Git history, not CLI installations, provider credentials, source repos, or temporary run artifacts. Install and authenticate your chosen agent CLIs separately. Read `README.md` for the adapter contract and `team.pi.example.json` for an example. Checkouts aren't a security sandbox.

## Verified and next step

The tests use fake CLIs and cover stdin and argument prompts, isolated checkouts, patch handoff, and timeout. No live model calls or cross-harness run have been verified yet.

Next, run the pilot in the README on a disposable repo. Use Pi (or another CLI) for implementation and a different harness for review. Compare the results with the same implementer running solo on the same task and baseline. Before adding features, check whether independent review changed a decision or caught a missed case.
