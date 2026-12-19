# Switchboard

**One command, two coding agents.** Switchboard takes a coding task, decides whether
Claude Code or Codex should do it, runs that agent in its own git worktree, checks the
result with your repo's tests, and learns from every outcome which agent wins which kind
of task.

```sh
sb run --test "go test ./..." "fix the flaky test in payments"
```

It drives the official CLIs (`claude -p` and `codex exec`), so it works with the Claude
and ChatGPT plans you already have. Switchboard never reads, copies or forwards their
login files; it only starts the programs.

> Status: early. Weekend one of the plan: run either agent on a repo, in a worktree,
> with tests and an outcome log. Rules-based routing only for now.

## Architecture

```mermaid
flowchart LR
    U(["You: sb run 'task'"]) --> CLI[cmd/sb<br/>CLI]
    CLI --> R{internal/router<br/>pick agent + mode}

    subgraph Routing levels
        direction TB
        L1[1. Rules<br/>keywords, file types]
        L2[2. Classifier<br/>free-tier model]
        L3[3. Learned router<br/>nearest past tasks]
        L3 -. falls back to .-> L2 -. falls back to .-> L1
    end
    R --- L1

    R -->|decision| WT[internal/worktree<br/>git worktree on sb/#lt;id#gt;]
    WT --> A{internal/agent<br/>Agent interface}
    A -->|claude -p<br/>stream-json| CC[Claude Code CLI]
    A -->|codex exec<br/>--json| CX[Codex CLI]
    A -->|tests and CI| FK[Fake agent]
    CC & CX & FK -->|edits files| WT

    A -->|normalised events| V[internal/verify<br/>run repo tests]
    V --> D[Diff + result<br/>keep or drop]
    D --> U
    V --> S[(internal/store<br/>outcome log)]
    S -->|scores train| R
```

**How to read it.** A task enters through the `sb` CLI. The router picks an agent: today
by keyword rules, later by a cheap classifier and then by a router learned from your own
outcomes, each level falling back to the one below. Switchboard creates a fresh git
worktree on an `sb/<id>` branch, and the chosen adapter starts the real CLI inside it,
turning its JSON stream into one common event type. When the agent stops, the verifier
runs your test command in the worktree. You see the diff and the test result, the
changes stay on the `sb/<id>` branch, and the run (task, agent, reason, pass or fail,
time, cost) is written to the outcome log. That log is what teaches the router which
agent to pick next time.

## Install

```sh
go install github.com/hsraktu17/harness/cmd/sb@latest
```

You also need the agents you want to use, already logged in:
[Claude Code](https://code.claude.com/docs/en/headless) and
[Codex CLI](https://learn.chatgpt.com/docs/non-interactive-mode).

## Interactive TUI

Run plain `sb` in a terminal (or `sb tui`) for a full-screen app:

```sh
sb tui [--repo DIR] [--test CMD] [--timeout D] [--sandbox docker]
```

`--test` fills the tests field for every task; you can still edit it per task.
`sb tui` needs a terminal; in scripts use `sb run --plain`.

**Home.** Type the task. Below it, a live preview shows which agent the router
would pick and why. Pick an agent yourself (`auto`, `claude`, `codex` or
`fake`; `auto` leaves it to the router) and set the test command, then press
`enter` to run. The last few runs are listed at the bottom.

| Key | Action |
| --- | --- |
| `enter` | run the task |
| `alt+enter` or `ctrl+j` | new line in the task |
| `tab` / `shift+tab` | next / previous field |
| `ctrl+n` | next agent (`←→` when the agent field has focus) |
| `ctrl+r` | run history |
| `ctrl+c` | quit |

**Run.** The agent's live progress, then the diff and the test result.

| Key | Action |
| --- | --- |
| `k` | keep the change on its `sb/<id>` branch |
| `d` | drop the change and the branch |
| `tab` | switch between the log and the diff |
| `ctrl+c` | stop the agent |
| `q` | keep the change and go back home |

**History** (`ctrl+r`). Every past run, with per-agent stats.

| Key | Action |
| --- | --- |
| `↑↓` or `j`/`k` | move |
| `a` | filter by agent |
| `/` | filter by task text |
| `enter` | show the run's details |
| `r` | load the task on home to run it again |
| `esc` | back |

## Usage

```sh
# Open the interactive TUI (same as sb tui)
sb

# Let the router choose
sb run --test "go test ./..." "fix the flaky test in payments"

# Force an agent
sb run --agent codex "review the order service for N+1 queries"

# See the routing decision without running anything
sb route "write tests for the refund handler"

# Try it with no agent installed
sb run --agent fake --test "test -f FAKE.md" "add a note"

# Run the agent and the tests in a Docker container
sb run --sandbox docker --test "go test ./..." "fix the flaky test in payments"

# Compare agents on a fixed task suite
sb eval evals/smoke.json
```

In a terminal, `sb run` opens an interactive view: the agent's live progress,
then the diff and the test result, then you press `k` to keep the change or
`d` to drop it (`tab` switches between the log and the diff, `ctrl+c` stops
the agent). When the output is not a terminal, or with `--plain`, it prints
plain lines and keeps the change.

`sb run` exits with status 1 when the agent fails or the tests fail, so
scripts and CI can tell. When the agent fails, the tests are skipped: they
would run on whatever it left behind and could pass on an unchanged repo.

Flags for `sb run`: `--agent`, `--test`, `--timeout` (default 20m), `--keep`
(keep the `sb/<id>` branch in plain mode, default true), `--repo` (default
`.`), `--plain`.

Outcomes are appended to `~/.switchboard/outcomes.jsonl`.

## Evals

`sb eval suite.json` runs every task in a suite through each agent, in a fresh worktree
at a pinned commit, and reports pass rate, time and cost per agent, plus how often the
router picked an agent that passed. See [docs/evals.md](docs/evals.md) for the suite
format.

## Layout

| Path | What it does |
| --- | --- |
| `cmd/sb` | CLI entry point |
| `internal/router` | Picks an agent; level 1 keyword rules |
| `internal/agent` | `Agent` interface, Claude Code, Codex and fake adapters |
| `internal/worktree` | One git worktree and branch per task |
| `internal/verify` | Runs the repo's test command |
| `internal/store` | Outcome log (JSON lines now, SQLite next) |
| `internal/eval` | Runs a task suite through each agent and scores it |
| `internal/runner` | Ties the stages together as a session: start, events, finish, keep or drop |
| `internal/tui` | Interactive TUI for `sb`, `sb tui` and `sb run` (Bubble Tea) |
| `internal/sandbox` | Runs agents and tests in a Docker container (`--sandbox docker`) |
| `sandbox/` | Dockerfile for the agent image |
| `slt` | Service-level tests with [Grill](https://github.com/Swiggy/grill) and mock CLIs |

## Isolation

By default the agent runs on your machine, in its own git worktree. Add
`--sandbox docker` to `sb run` or `sb eval` to run the agent and the test
command in a throwaway container instead:

```sh
docker build -t switchboard-agent:latest sandbox/    # once
sb run --sandbox docker --test "go test ./..." "fix the flaky test in payments"
```

Inside the container the agent sees only its worktree (read-write) and the
repo's git data (read-only). Your home directory, SSH keys, cloud credentials,
other repos and environment stay outside. It runs as your user, with all
Linux capabilities dropped, `no-new-privileges`, a process limit, and `HOME`
and `/tmp` on throwaway tmpfs mounts. Only these variables are passed in, and
only when they are set: `ANTHROPIC_API_KEY`, `CLAUDE_CODE_OAUTH_TOKEN`,
`OPENAI_API_KEY`, `CODEX_API_KEY`. `~/.codex` is mounted so Codex can use its
login. The container keeps network access, because the agents need their APIs.

Signing in inside the container:

- **Claude Code:** on a Mac it keeps its login in the Keychain, which a
  container can't read. Run `claude setup-token` once and
  `export CLAUDE_CODE_OAUTH_TOKEN=...`, or set `ANTHROPIC_API_KEY`.
- **Codex:** signing in once on your machine (`codex login`) is enough, since
  `~/.codex` is mounted.

`sandbox/Dockerfile` has Go, git, Claude Code and Codex. If your tests need
another toolchain, build your own image on top of it and pass
`--sandbox-image`.

## Testing

```sh
go test -race ./...                 # unit tests
go test -tags slt ./slt/...         # service-level tests
golangci-lint run                   # lint (config in .golangci.yml)
```

The service-level tests build the real `sb` binary and drive it from outside,
using Swiggy's [Grill](https://github.com/Swiggy/grill) for stubs, actions,
assertions and cleaners. Mock `claude` and `codex` programs
(`slt/testdata`) sit on the `PATH` and print the same JSON streams the real
CLIs print, so the tests cover the real adapters, routing, worktrees, the
outcome log and `sb eval` without calling a model.

CI runs four jobs on every push and pull request: build (with a `go mod tidy`
check and `go vet`), lint, unit tests with the race detector and coverage,
the service-level tests (including the Docker sandbox, with a mock image) plus a
smoke eval, and a build of the real agent image.

## Safety

- Agents only ever run inside a throwaway worktree, never your working branch.
- Codex runs with `--sandbox workspace-write`; Claude Code gets a fixed list of allowed tools.
- `--sandbox docker` runs the agent and the tests in a container that sees only the worktree (see Isolation).
- Nothing is sent anywhere except to the agent CLIs you have installed.
- CI uses the fake agent and mock CLIs only. Never put your own logins in CI.

## Roadmap

1. Rules from `switchboard.yaml`, SQLite outcome log, fallback when an agent hits a limit, `sb stats`
2. Classifier routing on a free-tier model
3. Write-then-review mode
4. Race mode (both agents, keep the one whose tests pass)
5. Learned router over your scored tasks
6. Public benchmark suite for `sb eval`: how often the router picks the winner

## License

Apache 2.0. See [LICENSE](LICENSE).
