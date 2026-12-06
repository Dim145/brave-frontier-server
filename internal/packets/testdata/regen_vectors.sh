#!/usr/bin/env bash
# Regenerates glaze_vectors.golden: compiles glaze_vectors.cpp with the g++ of the oracle's
# build image (bf-server-build, g++ 14, -std=gnu++23, like the server's Debug
# build) and the glaze 6.5.1 headers installed by vcpkg in
# upstream/bf-private-server/server/out, then replays glaze_vectors.in.
#   internal/packets/testdata/regen_vectors.sh
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(cd "$HERE/../../.." && pwd)"
SERVER="$ROOT/upstream/bf-private-server/server"
VCPKG="out/build-linux-arm64/vcpkg_installed/arm64-linux/include"

[ -d "$SERVER/$VCPKG/glaze" ] || { echo "glaze absent : $SERVER/$VCPKG" >&2; exit 1; }

bash "$HERE/gen_cases.sh" > "$HERE/glaze_vectors.in"

docker run --rm \
    -v "$SERVER:/server:ro" -v "$HERE:/work" -w /work \
    bf-server-build:latest bash -c "
        set -e
        g++ -std=gnu++23 -g -I/server/packet-generator/assets/runtime/cpp -I/server/$VCPKG \
            glaze_vectors.cpp -o /tmp/glaze_vectors
        /tmp/glaze_vectors < glaze_vectors.in > glaze_vectors.golden
    "
echo "$(wc -l < "$HERE/glaze_vectors.golden") cas écrits dans glaze_vectors.golden"
