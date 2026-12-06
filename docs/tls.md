# TLS: API over HTTPS with your own CA (`--tls ca`)

By default (`--tls http`), the patched APK talks plain HTTP to your server. The `--tls ca` mode keeps **HTTPS for the API**: `/dls` discovery, guest accounts, `action.php`. It replaces the Go Daddy root pinned in `libgame.so` with **your CA**. The **game files** (`/content`, `/mst`) stay on **HTTP**.

Verified on 2026-11-08 on the emulator (AVD `bf-test`): discovery, guest login, Initialize (3.4 MB) and 251 files, up to the tutorial.

**The Gradle client (`client/`) does it differently since 2026-11-23**: for an HTTPS server with a public certificate (no player CA), the files also go over HTTPS, on the `resource` host of `/dls` (`BF_RESOURCE_HOST`, by default `BF_PUBLIC_HOST`); a proxy that redirects port 80 to HTTPS no longer gets in the way. With a player CA, they stay on HTTP: the MST tables go through the game's Java, which only knows the system authorities. The game follows no redirect: with the patched APK, or a "files host" entered without a scheme, the files stay on HTTP and that port must serve them without a redirect. The mechanism is in `client/README.md` ("Game files"); finding of 2026-11-23 in production: seasonal themes to download, port 80 redirected, game stuck.

## Principle (verified in `libgame.so`, SHA-256 `076c8ed1…`)
- **A single PEM** in the whole library: the "Go Daddy Class 2 Certification Authority" root, at file offset `0x2318F2F` (= virtual address).
  - 1,445 bytes (`-----BEGIN CERTIFICATE-----` up to `END CERTIFICATE-----` and `\n`), then a 0 byte. Next string right after (`9PWWebView`).
  - The slot is therefore 1,446 bytes, SHA-256 `cbfb7dcf…4605`.
- **Use** (`BFCertificateProvider`, `0xf48cb4`):
  - `BIO_new_mem_buf(pem, -1)`: the length is the one from `strlen`, so the trailing zero is enough;
  - `PEM_read_bio_X509`, then (`0xf48e1c`) `X509_STORE_add_cert(SSL_CTX_get_cert_store(ctx), x509)`.
  - It is therefore a trust anchor: the chain is verified by OpenSSL 1.1.0c / libcurl 7.52.1, with no strict comparison of the certificate. The system store is not used.
- `bfpatch.py --tls ca` writes the CA at this offset, padded with zeros. Before writing, it checks the SHA-256 of the lib, the fingerprint of the original 1,446 bytes, then that the CA is a single PEM of at most 1,445 bytes, self-signed, `CA:TRUE`, not expired (via `openssl`). Nothing is written if anything differs.
- The 7 `https://` sites are **not** touched. The client prefixes the discovery host, `game` and `gumilive` with `https://`; the `resource` host gets another literal, `http://`, hard-coded. Nothing else to patch to keep the files on HTTP.

## 1. CA and server certificate
```bash
scripts/tools.sh bash scripts/tls-gen.sh --san 10.0.2.2 --san 192.0.2.23 --san bf.example.org
```
- Writes to `data/keys/tls/` (outside git): `ca.crt`, `ca.key`, `server.crt`, `server.key`.
- CA: 20 years, ECDSA P-256 (566-byte PEM). `--key rsa` gives RSA 2048 (~1,200 bytes, also fits).
- Server certificate: 10 years (`--server-days`), `serverAuth`, one SAN per `--san` (DNS name or IP).
- **The client checks the name**: the certificate must cover the APK's discovery host. A single certificate can cover the emulator (10.0.2.2), the phone (the Mac's IP) and a domain.
- Existing files are never overwritten by `patch-apk.sh`; `tls-gen.sh` keeps the existing CA (`--force` to create a new one).
- `ca.key` must never leave the machine.

## 2. The APK
```bash
scripts/tools.sh bash scripts/patch-apk.sh --tls ca --files 10.0.2.2:9960 \
    "Brave+Frontier_2.19.6.0_APKPure.apk" 10.0.2.2:9443
# produces data/out/bf-tls-10-0-2-2-9443.apk
```
- `<host:port>`: the API (HTTPS), **19 characters at most**, as in `http` mode.
- `--files host:port`: the files host (HTTP), 56 characters at most (default: same host, port 9960).
- `--san` (repeatable): certificate names if `patch-apk.sh` must create it (otherwise `tls-gen.sh` separately, see 1).
- Default package and name: `sg.gumi.bravefronttls`, "BF TLS (local)" (same lengths as the original), to coexist with the dev APK (`sg.gumi.bravefrontdev`) and the original.
- The `http` mode (no option) has not changed: the APK produced is byte-for-byte identical to the old one.
- Emulator: `BF_PKG=sg.gumi.bravefronttls scripts/emu.sh install data/out/bf-tls-10-0-2-2-9443.apk`, then `launch`, `logcat`.

## 3. Reverse proxy
TLS terminates **in front of** bfserver, which stays on HTTP on 8080.

### Provided Compose
```bash
BF_TAG=tls docker compose -p bf-tls -f docker/dev/compose.yaml -f docker/dev/compose.tls.yaml up -d --build
BF_TAG=tls docker compose -p bf-tls -f docker/dev/compose.yaml -f docker/dev/compose.tls.yaml down -v
```
- Overlay of `docker/dev/compose.yaml`: adds the `tls` service (Caddy 2.11, image pinned by tag and digest, config in `docker/tls/Caddyfile`).
- Caddy listens on 9443, serves `data/keys/tls/server.crt` and `server.key`, relays to `bfserver:8080`. `auto_https off`: no automatic certificate.
- TLS 1.2 required on the proxy side (OpenSSL 1.1.0c, TLS 1.2 at most); the file allows it explicitly, along with 1.3.
- The files are still served over HTTP by the `capture` proxy (port 9960).
- Variables: `BF_PUBLIC_HOST` (API, default `10.0.2.2:9443`), `BF_RESOURCE_HOST` (files, default `10.0.2.2:9960`), `BF_TLS_API_PORT`, `BF_TLS_FILES_PORT`, `BF_TLS_DIR`.
- If bf-dev is already running, it holds 9960: pick another port (`BF_TLS_FILES_PORT=9961 BF_RESOURCE_HOST=10.0.2.2:9961`) and give it to `--files`.

### Production (Caddy, nginx, Traefik)
Same rules for all:
- certificate `server.crt` (or one from another CA, but then that CA is the one to patch) and its key;
- **TLS 1.2 allowed**; ECDHE suites with the certificate's key type (ECDSA by default);
- relay to `bfserver:8080` keeping the `Host` header;
- set `X-Forwarded-For` to the address seen by the proxy, **replacing** the one the client sends, and `X-Forwarded-Proto`. The server only reads them if the proxy is in `BF_WEB_TRUSTED_PROXIES`; it then takes the address from the header for the admin login rate limiting, the public site's and the audit log. A header copied from the client would let it choose its address, and so get around these limits;
- patched APK (or Gradle client with a "files host" on HTTP): expose the files over plain HTTP, **without redirect**, on the `BF_RESOURCE_HOST` host. It is the same bfserver: a second HTTP listener (port 80 or other) relaying to it, or the `capture` proxy. The up-to-date Gradle client, for its part, fetches the files over HTTPS on the same listener as the API.
- **keep idle connections for at least `BF_HTTP_IDLE_TIMEOUT`** (300 s by default, intended deviation E45). The up-to-date client keeps its connections until this delay minus 10 s, which the server announces to it.
  - Defaults: Caddy 5 min, nginx 75 s (`keepalive_timeout`), Traefik 180 s (`respondingTimeouts.idleTimeout`).
  - If the proxy cuts earlier, lower `BF_HTTP_IDLE_TIMEOUT` to its delay. Otherwise, the client sees the connection closed and opens a new one: nothing breaks, but over HTTPS each reconnection redoes a TLS handshake.

nginx example (`$remote_addr` and not `$proxy_add_x_forwarded_for`, which would keep the client's value):
```nginx
server {
    listen 9443 ssl;
    ssl_certificate     /certs/server.crt;
    ssl_certificate_key /certs/server.key;
    ssl_protocols       TLSv1.2 TLSv1.3;
    client_max_body_size 64m;
    keepalive_timeout   300s;
    location / {
        proxy_pass http://bfserver:8080;
        proxy_set_header Host $host:$server_port;
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_buffering off;
    }
}
server {
    listen 9960;
    location / {
        proxy_pass http://bfserver:8080;
        proxy_set_header Host $host:$server_port;
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

## 4. The two hosts of `/dls`
`/dls` announces `game` and `gumilive` (= `BF_PUBLIC_HOST`, prefixed with `https://` by the client) and `resource` (= `BF_RESOURCE_HOST`, prefixed with `http://`). They may differ.
- `BF_PUBLIC_HOST` must be **the APK's discovery host** (same name, same port), and covered by the certificate.
- `BF_RESOURCE_HOST` is the HTTP host of the files, with its port: it is `--files`. The server does not receive the scheme, only the host.
- The encrypted `/dls` response must not exceed 512 Base64 characters: short hosts.
- The MST re-download host (56-character slot) is set to `--files`.
- **The web pages the client opens (Account, shop) need `BF_WEB_BASE_URL=https://<host>`** when the API is reached over HTTPS: without it their address is `http://` followed by `BF_PUBLIC_HOST` ([accounts.md](accounts.md), "The base of the address"), which an HTTPS port does not answer (seen on 2026-12-06 with the `--shop` button behind a TLS proxy).

## 5. Limits
- **A single CA**, 1,445 bytes at most (ECDSA P-256 recommended). An APK has only one domain or one CA.
- **Files over HTTP**, hard-coded in the client: port 9960 (or equivalent) must stay open.
- **Web pages (WebView)**: the terms of use and the announcements (`https://<host>/bf/web/terms.htm`) go through the Android WebView, which uses the **system store** and not the patched CA. Observed: `Trust anchor for certification path not found`, black frame under "Terms and Conditions". The "I Agree" button works anyway. To display them, install `ca.crt` in the device's certificates (Android 7 and later: the app must accept user CAs, which was not tried here).
- **Renewal**: as long as `ca.crt` does not change, a new server certificate (`tls-gen.sh --renew --san …`) goes on the proxy **without repatching or reinstalling** the APK. Changing the CA requires repatching and reinstalling.
- The APK's discovery host only changes through a repatch.
- Pinning: any other CA is rejected (tested: certificate from another CA, no request reaches bfserver any more).

**Lead for a real domain (not tried): the public ISRG Root X2 root instead of a private CA.**
- ISRG Root X2 is Let's Encrypt's ECDSA root: P-384, PEM of about 790 bytes, which fits in the 1,445 bytes.
- Patch the APK with `--ca-pem isrg-root-x2.pem` (public certificate from letsencrypt.org, no private key involved).
- Put on the proxy an **ECDSA** Let's Encrypt certificate, whose chain (intermediate E5 to E9) goes up to ISRG Root X2.
- The game then trusts the domain through the patched root, and the WebView through the system store, where ISRG Root X2 is present.
- Advantages: the web pages display, and the certificate renews on its own (ACME from Caddy or Traefik), without a repatch as long as Let's Encrypt keeps this root.
- To check before relying on it:
  - the chain served by the proxy must go up to X2 (without the cross-signature by X1);
  - the client (OpenSSL 1.1.0c) must validate it.

## Test of 2026-11-08 (emulator, API 10.0.2.2:9443, files 10.0.2.2:9961)
Logs of the TLS proxy and of bfserver:
```
GET /dls?PARAM=…                       200  HTTP/1.1 (TLS)
GET /accounts/guest/login/?dn=…        200
POST /bf/gme/action.php                200  (Initialize, 3,4 Mo)
GET /bf/gme/featureCheck.php           200
```
- 251 file `GET`s through the `capture` proxy, over HTTP.
- Title screen, then tutorial ("Background DLC" warning).
- Certificate from another CA: the relaunched game no longer sends any request.

The proxy relays all paths to `bfserver` (`reverse_proxy` without a filter): `GET /bf/gme/action/getServerTimeZone.php`, the server time zone that the up-to-date client reads at launch (intended deviation E44), goes through like `getServerTime.php`. The up-to-date client requests it over HTTPS with the CA entered by the player.
