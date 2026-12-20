# sb review: the strict review

`sb review` reviews a Go repository the way a strict senior reviewer would,
then writes one report with every finding ranked by severity. CI runs it on
every pull request and every push to `main`.

```sh
sb review                          # everything, whole repo
sb review --base origin/main       # mark findings in the change since main
sb review --checks fast            # quick pre-push set (about 30s)
sb review --checks security        # secrets, gosec, govulncheck, probes, fuzz
sb review --llm claude --base main # add a read-only LLM reviewer
sb review --list                   # what each check does
```

It exits 1 when a **new** finding is at `--fail-on` (default `high`) or worse.

## Checks

| check | what it looks for | tool |
|---|---|---|
| build | the module, tests and tagged suites compile | go |
| mod-tidy | `go.mod`/`go.sum` tidy; modules match `go.sum` | go |
| gofmt | every file formatted | gofmt |
| vet | suspicious constructs, all build tags | go vet |
| staticcheck | bugs, dead code, misuse of APIs | staticcheck |
| lint | the repo's `.golangci.yml` | golangci-lint |
| secrets | API keys, tokens, private keys in tracked files, and in history with gitleaks | built in, gitleaks |
| gosec | command injection, path traversal, weak permissions and crypto | gosec |
| govulncheck | known vulnerabilities in code the module reaches | govulncheck |
| tests | unit tests pass under `-race`; coverage at least `--min-coverage` | go test |
| slt | service-level tests with mock claude/codex CLIs | go test -tags slt |
| e2e | the built `sb` binary driven through every command with the fake agent | go test -tags e2e |
| probes | penetration-test-style attacks on Switchboard's own surfaces | go test -tags pentest |
| fuzz | every `Fuzz` target for `--fuzztime` | go test -fuzz |
| llm-review | a strict model reviewer, read-only, in a throwaway worktree (only with `--llm`) | claude or codex |

A check whose tool is not installed is skipped with a note. `--strict` turns
that into a high finding, so CI cannot pass by not running something. Install
the tools with the versions CI pins (see `.github/workflows/ci.yml`):

```sh
go install honnef.co/go/tools/cmd/staticcheck@v0.8.2
go install github.com/securego/gosec/v2/cmd/gosec@v2.30.0
go install golang.org/x/vuln/cmd/govulncheck@v1.11.0
go install github.com/zricethezav/gitleaks/v8@v8.30.1
```

## Security probes

`pentest/` holds probes that attack this repo's own code, locally only: no
network, no real agent CLI, no `docker run` (Docker probes inspect the argv
the sandbox builds). A probe passes when the code is safe and fails with a
`FINDING {json}` line when it finds the weakness. They cover sandbox escape
through the worktree's git metadata, argument injection into the claude,
codex and git command lines, output that stalls a run, colliding run IDs,
unbounded buffers, open sandbox networking and file permissions.

```sh
go test -tags pentest -count=1 ./pentest/...
```

## End-to-end tests

`e2e/` builds `sb` once and drives it from outside with only the fake agent.
Every call gets its own repo and `HOME`, and `PATH` starts with tripwire
`claude`, `codex` and `docker` scripts, so a real CLI can never run.

```sh
go test -tags e2e -race -count=1 ./e2e/...
E2E_RACE=1 go test -tags e2e ./e2e/...         # also build sb with -race
E2E_KNOWN_ISSUES=1 go test -tags e2e ./e2e/... # include known-bug tests
```

## The baseline

`.review/baseline.json` lists findings that are known and accepted for now,
each with a reason. They stay in the report under "Known findings" but do not
fail the review; a finding that gets worse, or any new one, still does. When
an issue is fixed, `sb review` prints that its entry is stale: delete it.

```sh
sb review --update-baseline   # accept everything at --fail-on or worse (edit the reasons)
```

Use it to turn the gate on before every old issue is fixed, never to hide a
new one.

## The LLM reviewer

`--llm claude` or `--llm codex` adds a reviewer that reads the diff against
`--base` (or the whole repo) with a strict prompt and answers in JSON. Claude
gets only Read, Glob and Grep; Codex runs with `--sandbox read-only`; both run
in a throwaway worktree that is removed afterwards. It uses whatever login the
CLI already has, and costs model usage, so CI does not run it. `--llm fake`
exercises the same path without a model.
