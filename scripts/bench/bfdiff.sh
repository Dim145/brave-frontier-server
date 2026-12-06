#!/usr/bin/env bash
# bfdiff for the bench: same arguments as scripts/bfdiff.sh (networks BFDIFF_NET_A, BFDIFF_NET_B),
# run with docker/diff/compose.yaml of the tree under test (BENCH_TREE), which mounts that tree on
# /src. Files do not go through the shared mount, which Docker Desktop may serve stale (and the
# tree's data/ may be a link the container cannot follow):
#   - every argument that is a file outside the tree's cmd/ (scenario, extra rules, corpus
#     capture) is pushed by a tar stream into a Docker volume (BENCH_VOL) and replaced by its path
#     there;
#   - -out and -json point into the same volume, in a folder of this call; the results come back
#     to the host by a tar stream, into the folders asked for (new folders of the run).
#   - "extract -o FILE" works the same way.
# The volume is removed by run.sh at the end (docker volume rm).
source "$(dirname "$0")/lib.sh"
cd "$BENCH_TREE" || exit 2
CALL="c$$-$RANDOM"
VM=/bench
out="" json="" opath="" prev=""
stage=()
args=()
n=0
for a in "$@"; do
    case "$prev" in
        -out) out=$a; a="$VM/$CALL/out" ;;
        -json) json=$a; a="$VM/$CALL/report.json" ;;
        -o) opath=$a; a="$VM/$CALL/extract.json" ;;
        *)
            if [ -f "$a" ] && [[ "$a" != cmd/* ]]; then
                n=$((n + 1))
                stage+=("$a")
                a="$VM/$CALL/in/$n-$(basename "$a")"
            fi
            ;;
    esac
    args+=("$a")
    prev=$a
done
net_a="${BFDIFF_NET_A:-$BENCH_ORACLE_NET}"
net_b="${BFDIFF_NET_B:-$BENCH_NET}"
for net in "$net_a" "$net_b"; do
    if ! docker network inspect "$net" >/dev/null 2>&1; then
        echo "bench bfdiff.sh: Docker network $net missing." >&2
        exit 2
    fi
done
for v in bf-gomod bf-gocache "$BENCH_VOL"; do
    docker volume create "$v" >/dev/null
done
docker run --rm -v "$BENCH_VOL:$VM" alpine:3.23 mkdir -p "$VM/$CALL/in" "$VM/$CALL/out"
i=0
for f in ${stage[@]+"${stage[@]}"}; do
    i=$((i + 1))
    docker run --rm -i -v "$BENCH_VOL:$VM" alpine:3.23 sh -c "cat > '$VM/$CALL/in/$i-$(basename "$f")'" <"$f"
done
BFDIFF_NET_A="$net_a" BFDIFF_NET_B="$net_b" \
    docker compose -f "$BENCH_TREE/docker/diff/compose.yaml" run --rm -T -v "$BENCH_VOL:$VM" bfdiff "${args[@]}"
status=$?
if [ -n "$out" ]; then
    mkdir -p "$out"
    docker run --rm -v "$BENCH_VOL:$VM" alpine:3.23 sh -c "cd '$VM/$CALL/out' && tar -cf - ." | tar -C "$out" -xf -
fi
if [ -n "$json" ]; then
    mkdir -p "$(dirname "$json")"
    docker run --rm -v "$BENCH_VOL:$VM" alpine:3.23 cat "$VM/$CALL/report.json" >"$json" 2>/dev/null
fi
if [ -n "$opath" ]; then
    mkdir -p "$(dirname "$opath")"
    docker run --rm -v "$BENCH_VOL:$VM" alpine:3.23 cat "$VM/$CALL/extract.json" >"$opath"
fi
docker run --rm -v "$BENCH_VOL:$VM" alpine:3.23 rm -rf "$VM/$CALL"
exit $status
