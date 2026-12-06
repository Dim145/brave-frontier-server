#!/usr/bin/env bash
# Generates the CA and the server certificate of the "bfpatch --tls ca" mode, in the tools container:
#   scripts/tools.sh bash scripts/tls-gen.sh --san 10.0.2.2 --san bf.example.org
#   scripts/tools.sh bash scripts/tls-gen.sh --san bf.example.org --renew     # new certificate, same CA
#
# Produces in data/keys/tls/ (outside git, never committed):
#   ca.crt  ca.key      the CA (20 years), to patch into libgame.so: ca.crt fits in 1,445 bytes
#   server.crt server.key   the reverse proxy certificate (10 years), signed by the CA
#
# Options:
#   --san NAME      DNS name or IP address of the server certificate (repeatable; at least one). The client
#                   checks the name: it must be the APK's discovery host.
#   --key ec|rsa    key type (default ec: ECDSA P-256, PEM of ~600 bytes; rsa: RSA 2048, ~1,200)
#   --dir DIR       output directory (default /data/keys/tls in the container)
#   --server-days N validity of the server certificate (default 3650)
#   --renew         keeps the existing CA and only redoes the server certificate (no repatch)
#   --force         also replaces the CA (the APK will have to be repatched and reinstalled)
set -euo pipefail

DIR=/data/keys/tls
KEY=ec
SERVER_DAYS=3650
CA_DAYS=7305          # 20 years
RENEW=0 FORCE=0
SANS=()
while [[ $# -gt 0 ]]; do
    case "$1" in
        --san)          SANS+=("${2:?--san NOM}"); shift 2 ;;
        --key)          KEY=${2:?}; shift 2 ;;
        --dir)          DIR=${2:?}; shift 2 ;;
        --server-days)  SERVER_DAYS=${2:?}; shift 2 ;;
        --renew)        RENEW=1; shift ;;
        --force)        FORCE=1; shift ;;
        *) echo "unknown option: $1" >&2; exit 2 ;;
    esac
done
[[ ${#SANS[@]} -gt 0 ]] || { echo "at least one --san (DNS name or IP) is required" >&2; exit 2; }
[[ "$KEY" == ec || "$KEY" == rsa ]] || { echo "--key: ec or rsa" >&2; exit 2; }

MAX_PEM=1445          # slot of the Go Daddy PEM in libgame.so (see docs/tls.md)
mkdir -p "$DIR"; chmod 700 "$DIR"
cd "$DIR"
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT

genkey() {  # genkey FILE
    if [[ "$KEY" == ec ]]; then openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out "$1" 2>/dev/null
    else openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 -out "$1" 2>/dev/null; fi
    chmod 600 "$1"
}

if [[ -f ca.crt && -f ca.key && $FORCE == 0 ]]; then
    echo "existing CA kept: $DIR/ca.crt (--force to replace it)"
else
    if [[ -f ca.crt && $RENEW == 1 ]]; then echo "--renew without a usable CA" >&2; exit 1; fi
    genkey ca.key
    cat > "$tmp/ca.ext" <<X
basicConstraints = critical, CA:TRUE, pathlen:0
keyUsage = critical, keyCertSign, cRLSign
subjectKeyIdentifier = hash
X
    openssl req -new -key ca.key -subj "/CN=BF local CA" -out "$tmp/ca.csr"
    openssl x509 -req -in "$tmp/ca.csr" -signkey ca.key -days "$CA_DAYS" -sha256 \
        -extfile "$tmp/ca.ext" -out ca.crt 2>/dev/null
    echo "CA created: $DIR/ca.crt (valid $CA_DAYS days)"
fi

size=$(wc -c < ca.crt | tr -d ' ')
if (( size > MAX_PEM )); then
    echo "ca.crt is $size bytes, more than the $MAX_PEM of the slot: use --key ec" >&2; exit 1
fi
echo "ca.crt: $size bytes (max $MAX_PEM)"

# Server certificate: one SAN per --san
san=""
for n in "${SANS[@]}"; do
    if [[ "$n" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ || "$n" == *:* ]]; then san+="IP:$n,"; else san+="DNS:$n,"; fi
done
san=${san%,}
genkey server.key
cat > "$tmp/srv.ext" <<X
basicConstraints = critical, CA:FALSE
keyUsage = critical, digitalSignature$([[ "$KEY" == rsa ]] && echo ", keyEncipherment")
extendedKeyUsage = serverAuth
subjectAltName = $san
subjectKeyIdentifier = hash
authorityKeyIdentifier = keyid
X
cn=${SANS[0]}
openssl req -new -key server.key -subj "/CN=$cn" -out "$tmp/srv.csr"
openssl x509 -req -in "$tmp/srv.csr" -CA ca.crt -CAkey ca.key -CAcreateserial -days "$SERVER_DAYS" \
    -sha256 -extfile "$tmp/srv.ext" -out server.crt 2>/dev/null
rm -f ca.srl
chmod 644 server.crt ca.crt; chmod 600 server.key
openssl verify -CAfile ca.crt server.crt
echo "server certificate: $DIR/server.crt (SAN $san, $SERVER_DAYS days)"
