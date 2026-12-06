# Brave Frontier: private server

A self-hostable private server to play **Brave Frontier Global 2.19.6.0** again, whose official servers closed on 2022-04-27. Written in Go, it is the port of the community C++ server (decompfrontier, then Seltraeh, then joppe2001), which it extends and fixes.

> **Fan project, unofficial.** It is neither affiliated with nor endorsed by gumi Inc. or Alim Co., Ltd. "Brave Frontier" and everything related to it belong to their rights holders.
>
> **This repository contains only code**: not the game client, nor its files, nor its tables. Everyone fetches the data themselves, from public sources: [docs/public-sources.md](docs/public-sources.md).

## What it does

- **The game**: it answers the protocol of the 2.19.6 client (188 requests). Tutorial, quests, summons, fusion and evolution, Bazaar, Arena, Colosseum, raids, Vortex, Frontier Gate, Frontier Hunter…
  - Its responses are compared with those of the C++ server by a dedicated tool (`cmd/bfdiff`).
  - The intended deviations are listed in [docs/intended-deviations.md](docs/intended-deviations.md).
- **The community data**: it also serves unit files missing from the archives, original battles and raids rebuilt from public captures, and a French column of the texts ([docs/public-sources.md](docs/public-sources.md#3-rebuilding-the-public-data)).
- **Operations**:
  - PostgreSQL or SQLite database, game files on disk or in an S3 bucket;
  - configuration through environment variables only;
  - `scratch` image, amd64 and arm64;
  - Prometheus metrics, `pg_dump` backups.
- **The web interface**, with no external resource ([docs/web.md](docs/web.md)):
  - **admin**: players, gates, events, announcements, gifts, shop, balance overlay… with accounts, audit log and two-factor authentication;
  - **in-game pages**: the ones the client opens;
  - **public site**: week, gates and rates, units with their battle animation, server status.
- **Player accounts**: a username and a password, to recover one's game on another phone ([docs/accounts.md](docs/accounts.md)).
- **The client**: `scripts/patch-apk.sh` patches your own APK to point at your server, without rebuilding it.
  - Options: HTTP or HTTPS with your CA, "Account" page, language choice, server shop.
  - Details: [docs/accounts-client.md](docs/accounts-client.md), [docs/tls.md](docs/tls.md).

## Install

1. **The game data**, from the public sources: [docs/public-sources.md](docs/public-sources.md).
2. **The server**, with PostgreSQL and S3: [docs/installation.md](docs/installation.md).
   - The image: `ghcr.io/dim145/brave-frontier-server:<version>`, published with each release.
   - Production example: `docker/prod/compose.yaml`.
3. **The Android client**, patched to point at your address: [docs/installation.md](docs/installation.md#8-the-android-client).

## Documentation

| Topic | Document |
|---|---|
| Installation, updates, common failures | [docs/installation.md](docs/installation.md) |
| Data sources and steps to rebuild them | [docs/public-sources.md](docs/public-sources.md) |
| Environment variables, S3 storage | [docs/s3.md](docs/s3.md) |
| PostgreSQL | [docs/postgresql.md](docs/postgresql.md) |
| Production data: the bundle and loading it into a bucket | [docs/production-data.md](docs/production-data.md) |
| Operations: metrics, backups, admin, content resume | [docs/operations.md](docs/operations.md) |
| API over HTTPS with your own CA | [docs/tls.md](docs/tls.md) |
| Player accounts, patched client | [docs/accounts.md](docs/accounts.md), [docs/accounts-client.md](docs/accounts-client.md) |
| Web interface | [docs/web.md](docs/web.md) and `docs/web/` |
| Intended deviations from the C++ server | [docs/intended-deviations.md](docs/intended-deviations.md) |
| Design and port of the server | [docs/DESIGN-go-server.md](docs/DESIGN-go-server.md), [docs/faithful-port.md](docs/faithful-port.md) |

## Develop

Everything goes through Docker: nothing to install on the machine, apart from Docker.

```bash
BF_GO_COPY=1 scripts/go.sh test ./cmd/... ./internal/...      # Go tests (those that need data are skipped without it)
docker compose -f docker/dev/compose.yaml up -d --build         # development server (data under data/)
```

| Path | Contents |
|---|---|
| `cmd/bfserver` | the server: startup, configuration, operations commands |
| `internal/` | protocol and encryption, game logic ported from the C++, database, storage, web interface |
| `cmd/bfdiff` | comparison of the responses of the C++ server and the Go server, on replayed scenarios |
| `cmd/genkeys`, `cmd/genpackets` | generation of the request table and of the packet structures |
| `analysis/` | protocol tables recorded from the client |
| `scripts/` | data retrieval, client patch, containerised tools |
| `docker/` | images and compose files: development, production, tests |
| `data/`, `upstream/` | game data and third-party repositories, **never tracked by git** |

## License

The code is released under the **GNU Affero General Public License v3.0 or later** ([LICENSE](LICENSE)), like the C++ server it ports.
- If you run a modified version as a network service, the AGPL requires you to offer its source code to its users.
- The structures generated from the C++ server's schemas (`internal/packets/*_gen.go`) fall under the MPL-2.0.
- The fonts, the icons and the list of common passwords keep their license.

The details are in [NOTICE](NOTICE).

## Acknowledgements

- [decompfrontier](https://decompfrontier.github.io/), the original server emulator, and its contributors.
- [Seltraeh](https://github.com/Seltraeh/server) and [joppe2001](https://github.com/joppe2001/bf-private-server), whose work this server ports.
- Those who preserved and published the game data:
  - the Gacha Games Archive on archive.org;
  - BluuArc;
  - Deathmax (cheahjs);
  - the BF-Legacy remake;
  - the contributors of the Brave Frontier wiki.
