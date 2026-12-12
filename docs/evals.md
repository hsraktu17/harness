# Evals

`sb eval` runs a fixed suite of tasks through each agent and scores the results, so a
routing change can be measured instead of guessed.

```sh
sb eval evals/smoke.json                         # Claude Code and Codex
sb eval --agents claude,codex --timeout 15m my-suite.json
sb eval --agents fake evals/smoke.json           # no models, for CI
```

## Suite file

```json
{
  "name": "go-backend",
  "tasks": [
    {
      "id": "flaky-retry-test",
      "repo": "https://github.com/you/payments",
      "commit": "a1b2c3d",
      "prompt": "fix the flaky retry test in payments",
      "test": "go test ./payments/...",
      "type": "bugfix"
    }
  ]
}
```

- `repo` is a local path (relative to the suite file) or a git URL, cloned once into
  `~/.switchboard/eval-repos`.
- `commit` pins the starting point so every agent gets the same code. Defaults to `HEAD`.
- `test` decides pass or fail. Pick a test that fails before the fix and passes after it.
- `type` is optional and groups tasks in later reports.

## What it measures

For each agent: tasks passed, pass rate, total time and total cost (Claude Code reports
cost; Codex does not yet).

For the router: of the tasks at least one agent solved, how often the router's pick was
an agent that passed. That number is the headline for the project; compare it with the
pass rate of "always Claude" and "always Codex".

Each agent runs in a fresh worktree at the task's commit, one run at a time. The full
report is written as JSON to `~/.switchboard/evals/` (or `--out`).

## Building a good suite

Start with 10 tasks from your own repos where you already know the fix: take a commit
that fixed a bug, check out its parent, and use the fix's test as `test`. Grow to 30 to 50
across bug fixes, refactors, new tests and small features before trusting the numbers.
