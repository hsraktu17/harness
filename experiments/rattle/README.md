# Rattle experiment: proving the sandbox's mount rule

An experiment, not part of `sb`. Nothing here is built or run by the Go code.

[Rattle](https://github.com/anthropics/rattle) is Anthropic's research-preview
language whose contracts and proofs are written in AnTT, its proof checker.
Anthropic says not to use either in production yet.

## Result

The proof goes through. AnTT accepts all 40 declarations with no holes and no
axioms, and its slow, separately verified kernel (`antt-core`) rechecks every
theorem below and says `passed`.

What is proved, about a model of the mount check in
`internal/sandbox/sandbox.go` (see `proof/src/Sandbox.antt`):

| Theorem | Says |
|---|---|
| `allowed-safe` | Every mount the fixed check allows resolves inside the repo's `.git` folder, and every read-write mount resolves inside the task's worktree or exactly at its git files (`.git/worktrees/<id>`). |
| `under-sound`, `exactly-sound` | The path checks mean what they say after the kernel resolves `.` and `..`: a "yes" really is inside (or exactly at) the folder. A look-alike such as `/repo/.git-evil` never counts as `/repo/.git`. |
| `fixed-mounts-pass` | The three mounts that fixed code would build from the host's own repo state pass the check, so the rule doesn't break normal runs. |
| `git-file-safe` | The guard for the `git add` escape: if the worktree's `.git` file points exactly at `.git/worktrees/<id>`, host git only reads that task's own git files. |
| `refuses-other-folder`, `refuses-dot-dot`, `refuses-look-alike` | Three paths an agent could write into the worktree's `.git` file today (`/home/you/.ssh`, a `../../..` climb, `/repo/.git-evil/...`) are all refused. |

## What this means for the Go code

The code on `main` builds its mounts from the worktree's `.git` file, which the
agent can rewrite, so none of these theorems hold for it. They hold for a check
that:

1. takes the repo's `.git` folder from the host's own repo (`worktree.Worktree.Repo`),
   never from the worktree;
2. refuses any mount path with `.` or `..` and compares whole path segments, not
   string prefixes (`strings.HasPrefix(wtGit, gitDir)` lets `/repo/.git-evil` through);
3. before every host `git add`/`git diff`/`git commit` in the worktree, checks
   that its `.git` file still says `gitdir: <repo>/.git/worktrees/<id>`.

## What Rattle couldn't express here

- **The full Rattle compiler wasn't built.** It takes 4 to 6 hours on 12 cores
  and 32 GB; the workspace had 4 cores and 15 GB, and there is no prebuilt
  release. So this is the AnTT spec and proof that a Rattle function's
  `requires`/`ensures` would point at, not a compiled Rattle function.
- **It isn't a proof about the Go code.** Rattle can't read Go. The proof is about
  the model; whether `sandbox.go` matches the model is checked by review and tests.
- **Symlinks, and changes between the check and `docker run`.** The model
  resolves paths by their text. A symlink in the worktree, or a file swapped
  after the check, is outside it. Resolve with `filepath.EvalSymlinks` and check
  again just before running.
- **Docker and git themselves.** That a `-v ...:ro` mount is really read-only,
  and that git only runs code named in its own config, are assumptions.

## Checking it yourself

```sh
git clone --depth 1 https://github.com/anthropics/rattle
(cd rattle/antt && cargo build --release -p antt -p antt-core)   # about 15 minutes
experiments/rattle/check.sh path/to/rattle
```
