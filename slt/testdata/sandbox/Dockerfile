# A tiny stand-in for sandbox/Dockerfile: the mock claude and codex CLIs
# instead of the real ones, so the sandbox tests need no login. The base is
# Docker's official Debian image with git, so the build needs no package
# downloads.
FROM buildpack-deps:bookworm-scm
COPY claude codex /usr/local/bin/
