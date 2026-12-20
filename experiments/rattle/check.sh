#!/bin/bash
# Checks the proof with AnTT, then rechecks each theorem with the slow kernel.
# Usage: experiments/rattle/check.sh PATH_TO_RATTLE_REPO
set -euo pipefail
rattle=$(realpath "${1:?give the path to a clone of github.com/anthropics/rattle}")
bin=$rattle/antt/target/release
cd "$(dirname "$0")/proof"
mkdir -p vendor
ln -sfn "$rattle/antt" vendor/antt
export ANTT_CACHE_DIR=$(mktemp -d)
"$bin/antt" check src
for t in allowed-safe under-sound exactly-sound fixed-mounts-pass git-file-safe \
         refuses-other-folder refuses-dot-dot refuses-look-alike; do
  printf '%s: ' "$t"
  "$bin/antt-core" --show "sandbox.Sandbox.$t" --allow-native-ext nat "$ANTT_CACHE_DIR" | tail -1
done
