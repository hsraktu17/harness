# The image sb uses for --sandbox docker: Claude Code, Codex, git and Go.
#
#   docker build -t switchboard-agent:latest sandbox/
#
# Add your project's own toolchain (Java, Python...) on top if its tests need it.
FROM golang:1.24-bookworm

ARG NODE_MAJOR=22
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates curl git ripgrep \
 && curl -fsSL https://deb.nodesource.com/setup_${NODE_MAJOR}.x | bash - \
 && apt-get install -y --no-install-recommends nodejs \
 && rm -rf /var/lib/apt/lists/*

RUN npm install -g @anthropic-ai/claude-code @openai/codex \
 && npm cache clean --force

# sb runs the container as your own user id with HOME on a tmpfs, so nothing
# an agent writes outside its worktree survives the run.
ENV HOME=/home/agent \
    GOPATH=/tmp/go \
    GOCACHE=/tmp/go-cache \
    DISABLE_AUTOUPDATER=1
WORKDIR /work
