#!/usr/bin/env bash
# Regenerates stdcxx_vectors.golden: compiles stdcxx_vectors.cpp with the g++ 14 of
# the oracle's build image (bf-server-build, aarch64), with -std=gnu++23 -g
# and no optimisation, like the server's Debug build, then runs it.
#   internal/util/testdata/regen_vectors.sh
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"

docker run --rm -v "$HERE:/work" -w /work bf-server-build:latest bash -c "
    set -e
    g++ -std=gnu++23 -g stdcxx_vectors.cpp -o /tmp/stdcxx_vectors
    /tmp/stdcxx_vectors > stdcxx_vectors.golden
"
echo "$(wc -l < "$HERE/stdcxx_vectors.golden") cas écrits dans stdcxx_vectors.golden"
