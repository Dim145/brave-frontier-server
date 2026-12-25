# Public sources of the game data

This repository contains **no game data**. The server needs it to run: the files the client downloads, the MST tables, the archives of the missions and units. Everyone fetches them themselves, from the public sources described here, with the repository's scripts.

For each source, this page says:
- where it is fetched from, and at which version (pinned in `scripts/sources.env`);
- under which license or condition;
- what our scripts take from it.

It also says what, in the data of our own server, does not come from a public source and will be missing (§ 2), then gives the steps to rebuild the public data, in order (§ 3).

**Common rules.**
- The game files belong to their rights holders (gumi Inc., Alim Co., Ltd.). They are used here for the preservation and interoperability of a closed game (Global on 2022-04-27). Do not redistribute them: not in a repository, not in a Docker image, not as a public download.
- Several community repositories have no license. Our scripts read them as data, never running their code, and nothing from them is copied into this repository.
- Everything runs in Docker: `scripts/tools.sh` starts the tools image (`docker/tools/Dockerfile`), which mounts the repository on `/repo` and `data/` on `/data`. The data lives under `data/` and `upstream/`, which git ignores.

## 1. The sources

| Source | Fetched by | Version | License or condition | What we take from it |
|---|---|---|---|---|
| Dump of the Global CDN (archive.org) | `fetch-data.sh download`, `extract` | content 21900, client 2.19.6; MD5 checked | game files (gumi, Alim) | all the content served to the client |
| C++ server `joppe2001/bf-private-server` | `fetch-data.sh clone` | commit `f9d0b5a` | AGPL-3.0-or-later; KDL schemas under MPL-2.0 | `system/` settings, packet schemas, the oracle for the tests |
| C++ server data `joppe2001/bf-private-server-data` | `fetch-data.sh clone` | commit `480a8e4` | no declared license | the archive: missions, AI, units, gates, rotations |
| Decoded MST tables (fork `Seltraeh/server`) | `fetch-data.sh clone`, `mstjson` | commit `34ccb59` | AGPL code; tables: game data | the server's tables |
| `MastroCaleb/BF-Legacy` (with Git LFS) | `fetch-data.sh bflegacy`, `scripts/lfs_fetch.py` | commit `9404de3` | no license; the README invites forking | the BF-Legacy unit file layer |
| `cheahjs/bfdb` | `fetch-data.sh clone` | commit `fdbdc7b` | MIT | the meaning of the obfuscated keys; nothing is run |
| `BluuArc/bfmt-data` | `fetch-data.sh clone` | commit `032f064` | no license | EU unit sheets: SP enhancements, skill texts, spheres |
| `cheahjs/bravefrontier_data` | `fetch-data.sh clone` | commit `7be4ee5` | no license | 2017 AI table, battles captured in 2014, Japanese names |
| 19 gists by cheahjs (2015-2016) | `fetch-data.sh gists` | head commit of each | no license | battles, raid quests, drops of 104 bosses |
| Fandom wiki "bravefrontierglobal" | `fetch-data.sh wiki` | exports of 2026-10-10, SHA-256 checked | CC BY-SA | bounds of the rebuilt battles (planned) |
| Global APK 2.19.6.0 | by hand | arm64 `libgame.so` checked | game client (gumi) | the patched client, interface texts |
| EU APK 1.6.9 (archive.org) | by hand | 2018-09-18 | game client (gumi Europe) | the French interface, five French images |
| Official EU forum (Wayback Machine) | **no script in the repository** | snapshots 2014-2019 | gumi Europe texts; no published condition | official French texts of the content |
| French fan wikis (Wayback Machine) | `scripts/frwiki.py` | snapshots 2014-2020 | CC BY-SA (Fandom); EU texts copied by fans | the EU client's French of unit names, skills and lore |

### 1.1 The Global CDN dump

- **Where**: archive.org, collection "Gacha Games Archive" (`gacha-archive`), file `Online/Brave Frontier/dv5bk1m8igv7v.cloudfront.net.zip`. The exact address is `CDN_DUMP_URL` in `scripts/sources.env`.
- **Version**: content 21900 of the Global 2.19.6 client. The zip weighs 2,854,575,443 bytes; its MD5 is `CDN_DUMP_MD5`, checked on download.
- **Condition**: these are the game files, kept by a preservation archive. No reuse license.
- **What we take from it**:
  - `download` downloads it into `data/archives/` (aria2c, resumable) and checks its MD5;
  - `extract` brings the CDN tree down to `data/game/assets/{content,mst}`: images, sounds, animations, text dictionaries (`sgtext`), encrypted MST tables. This is the server's `game_content` root;
  - `mstjson` decrypts in it a table missing from the Seltraeh fork, `raid_boss_parts_mst` (key and name in `MST_EXTRA_RAID_BOSS_PARTS`; key found by the `hyrasch/bfanew` project).
- **What it lacks**: a few files the client requests (§ 2), and part of the unit files, in particular EU-only units.

### 1.2 The C++ server and its data

Our Go server is a port of the community C++ server (see `NOTICE`). Three repositories:

- **`joppe2001/bf-private-server`**, commit `f9d0b5a` (`JOPPE_SERVER_*`), AGPL-3.0-or-later, cloned into `upstream/bf-private-server`:
  - `server/deploy/system/` (`features.json`, `notice_info.json`, `brave_slots.json`) becomes the server's `system` root;
  - its KDL schemas (`server/packet-generator/assets`, MPL-2.0) are used to regenerate `internal/packets` (`cmd/genpackets`);
  - it serves as the oracle for the regression tests (`cmd/bfdiff`).
- **`joppe2001/bf-private-server-data`**, commit `480a8e4` (`JOPPE_DATA_*`), no declared license, cloned into `data/sources/bf-private-server-data`: its `archive/` directory (3,386 missions and their variants, 470 AIs, 2,260 units, gates, rotations, login campaigns, Brave Slots, boss drops…) becomes the server's `archive` root.
- **`Seltraeh/server`**, commit `34ccb59` (`SELTRAEH_*`), partial clone of `deploy/mst/`: the client's tables decoded to JSON. `mstjson` copies them into `data/game/mst-json`, with `raid_boss_parts_mst` (§ 1.1). This is the server's `mst` root.

### 1.3 BF-Legacy, with Git LFS

- **Where**: `MastroCaleb/BF-Legacy` on GitHub, a remake of the game in Unity. Commit `9404de3` (`BF_LEGACY_*`). No license; the README invites forking.
- **Fetching**:
  - `fetch-data.sh bflegacy` makes a partial clone of `Assets/BF_Assets/content/unit/` (about 280 MB on disk). It holds the unit CSVs (`unit_cgg`, `unit_*_cgs`).
  - The PNGs of the clone are only Git LFS pointers. `scripts/lfs_fetch.py` fetches the ones it is given through GitHub's "batch" API, without `git-lfs`, and checks the size and SHA-256 of each against its pointer. This volume counts against the repository owner's Git LFS quota: only request the files you are missing (`--max-bytes`, 200 MiB by default).
- **What we take from it**: a content layer (`scripts/bflegacy_layer.py`), served before the dump. It holds the sprite sheets, frame layouts, animations and artworks of the units missing from the dump. When only the EU client had a file, its EU version (`…__v2`) is placed under the name the Global client requests. The sorting is explained at the top of `scripts/bflegacy_layer.py`.
- **Limit**: the repository normalizes its texts to LF, whereas the CDN served CRLF. The CSVs are therefore the game's content, not its bytes; the client and our readers read both.

### 1.4 The community data extractions

All cloned by `fetch-data.sh clone` into `data/sources/`, read as data:

- **`cheahjs/bfdb`**, commit `fdbdc7b`, MIT license: Deathmax's data extractor. It documents the meaning of the tables' obfuscated keys; nothing from it is run.
- **`BluuArc/bfmt-data`**, commit `032f064`, no license: one JSON sheet per unit, skill, item and mission, for Global, EU, Japan and Korea.
  - `scripts/units_sp.py` rebuilds from it the SP enhancements of the EU Omni units.
  - `scripts/units_archive.py` takes from it the English skill texts of the EU units.
  - The EU sphere rows come from it too.
- **`cheahjs/bravefrontier_data`**, commit `7be4ee5`, no license: the AI table of May 2017 (`ai.json`), `MissionStart` responses captured in 2014 (`missions_parsed/`), Japanese data (`jp/info.json`, `jp/bbs.json`). We take from it:
  - the original battles (`scripts/fights_origin.py`);
  - the 2017 AI (`scripts/ai_2017.py`, `scripts/ai_matching.py`);
  - the raids (`scripts/raids_origin.py`).
- **19 gists by cheahjs** (2015-2016), no license: each gist is a small git repository, pinned to its head commit (`GISTS_CHEAHJS`). They hold original `MissionStart` responses (17 missions, 6 raid quests, Terminus 23 to 25) and the drops of 104 raid bosses (`gl_raid_boss.json`). They feed the same scripts.

### 1.5 The wiki

- **Where**: the official exports of the Fandom wiki "bravefrontierglobal", published by Fandom on 2026-10-10. `WIKI_DUMP_BASE` gives the address.
- **Files**:
  - `bravefrontierglobal_pages_current.xml.7z`: 56,229,408 bytes;
  - `…_pages_full.xml.7z`: 77,674,080 bytes, with the full history.
  - Their SHA-256 is in `sources.env` and checked on download (`fetch-data.sh wiki`).
- **License**: CC BY-SA. What comes out of it keeps the attribution and stays under `data/`.
- **Use**: planned to bound the rebuilt battles (number of waves, boss HP), not processed yet. Optional.

### 1.6 The Global APK

- **What**: Brave Frontier Global 2.19.6.0, package `sg.gumi.bravefrontier`, with its arm64 library. It is the last version of the game. It can be found on APK mirror sites, for example APKPure.
- **Only this build can be patched**: `scripts/patch-apk.sh` checks that the SHA-256 of `lib/arm64-v8a/libgame.so` equals `GLOBAL_LIBGAME_SHA256` (`076c8ed1…`), and that the APK carries its original signature, intact, from gumi Asia alone (`apksigner verify`, certificate SHA-256 `GLOBAL_APK_SIGNER_SHA256`, `a47e6152…`): every other file is copied as is, then re-signed with your key.
- **Condition**: it is the game client, property of gumi. Everyone provides their own; it is never redistributed, patched or not.
- **What we take from it**:
  - the client patched to point to your server ([installation.md](installation.md#8-the-android-client));
  - `assets/text_local.csv`, read by `scripts/language_fr.py`;
  - the table of requests and their keys, already extracted in `analysis/global_requests.tsv` and generated in `internal/protocol`.
- **Expected location**: the root of the repository (ignored by git). The scripts take the name as an argument; `language_fr.py` expects `Brave+Frontier_2.19.6.0_APKPure.apk` by default (`--global-apk` for another name).

### 1.7 The EU APK and its texts

- **Where**: archive.org, item `com.gumieurope.bravefrontier`: the EU APK 1.6.9 of 2018-09-18 (43 MB), with its metadata. To be placed in `eu-version/com.gumieurope.bravefrontier.apk` (ignored by git).
- **Condition**: game client, property of gumi Europe; never redistributed.
- **What we take from it**: `scripts/language_fr.py` reads its interface (`text_fr.csv` and `text_en.csv`) and five French images (`fr_*.png`) that have a localized equivalent in Global.
  - A key switches to French if it exists in Global with the same English and the same templates (`%d`, `<br>`…).
  - Output: the French column of the interface, `client_texts.json` for the overlay, plus `apk/text_local.csv` and `apk/fr_*.png` for `patch-apk.sh --language`.
- **What it does not have**: no unit, skill, item or quest names, no story. The EU content texts were sent by its server, now gone.

### 1.8 The official French threads of the EU forum

- **Where**: the official gumi Europe forum, `forum.bravefrontier-rpg.com` (XenForo, 2014-2019), closed, but archived by the Wayback Machine (`web.archive.org`). It holds the unit announcements, the update notes and the event announcements of the gumi Europe team, in French, German, Italian and Spanish.
- **Condition**: gumi Europe texts. The pages also carry player posts. No published reuse condition: keep under `data/`, never redistributed. To spare the Wayback Machine: one request at a time, a pause of at least one second, a generic `User-Agent`.
- **What we take from it**: `data/sources/eu-forum/textes_fr.tsv`, official French texts tied to a key of the Global client (1,025 keys: unit names, skills, SP enhancements, a few items and dungeons). `scripts/language_fr.py` places them after checking the numbers and the templates.
- **Missing script**: the pipeline that goes from the Wayback Machine index to the `textes_fr.tsv` file is not in the repository. It includes the CDX index of the threads, the first pages, the matching to the keys and the alignment with the English threads. See § 3.3.

### 1.9 The French fan wikis

- **Where**: two French wikis written by players and archived by the Wayback Machine:
  - `bravefrontierrpg.wikia.com` (2014-2018), whose unit pages copied the EU client's French: names, lore ("Histoire"), leader skill, BB, SBB, UBB and extra skill;
  - its successor `bravefrontierrpg.fandom.com/fr` (2019-2020).
- **Condition**: Fandom content under CC BY-SA, which quotes texts of gumi Europe. Kept under `data/sources/frwiki/`, never redistributed. To spare the Wayback Machine: one request at a time, a pause of two seconds, a generic `User-Agent`, and a backoff on 429 and 5xx answers.
- **Fetching**: the Wayback Machine's CDX index lists the captures (the query is at the top of `scripts/frwiki.py`). `frwiki.py fetch` takes one capture per title and skips the namespaces that are not articles (categories, users, templates, files). The old wiki gives 1,135 pages (about 130 MB), the newer one 340 (about 100 MB), which mostly repeat the old one's texts and add about 120 later units.
- **What we take from it**: candidate translations, never placed as they are (§ 3.2, step 8):
  - the fans added their own notes (gauge cost, odds); `frwiki.py parse` leaves out the block that holds them;
  - some texts are older than the game's last English (another number of hits), and a few are the fans' own words. The tool marks them as a doubt.
  - Against the 117 keys that the official forum texts also give, the wikis' text is the same for 58 of 60 names and within 10 % for 43 of 57 descriptions. The forum's announcements often add figures in brackets.
  - Together they give 3,677 unit texts still in English in the game (about 71,000 English words, two thirds of them lore); 189 are marked as a doubt.

## 2. What the public sources lack

The data of our own server also contains files and data taken from **BF Revive**, another private server. It is not a public source in the sense of this page. This data is neither in this repository nor in its images, and this page does not say how to obtain it. Whoever rebuilds from the public sources will not have it: here is what they will lack.

### 2.1 The pieces

| Piece | What it is | Without it |
|---|---|---|
| 13 files added to the dump | 4 real game files missing from the dump: `_dlcbundle/MapVillage/MapVillage_640x384.png` and `MapVillage_320x289.jpg` (village map), `_dlcbundle/layout_shop_topV2.csv` (shop layout), `_dlcbundle/event_total_token_earned1.png`; and 9 gate backgrounds `content/gacha/gacha_bg_*_bfr*.png` | the images are replaced by an empty image (§ 2.2): the village map was seen failing without it; the shop layout returns 404 when the client requests it (not tested without) |
| Unit file layer | 2,420 original files, for 308 units (201 EU units `7xxxxx`, 107 others): sprite sheets, frame layouts, animations, **artworks of the EU units** | these units do not have their files; BF-Legacy covers part of them (§ 3.2); the others cannot be published |
| Selector layouts | `_dlcbundle/layout_unit_selector_gacha.csv`, `…_details.csv`, `…_confirm.csv`: the **layout of the selection summons** ("Unit Pick", weekly 6★ selector). Missing from the dump, the APK and the other known sources; it is unknown whether they are gumi's | opening one of these gates loops on "Error occurred during download"; no server-side remedy today |
| `_bfr` tiles and backgrounds | the gate images **remade by BF Revive** (11 tiles `tile_*_bfr*.png`, 9 backgrounds `gacha_bg_*_bfr*.png`) named by the C++ server's gate rotation (`summon_rotation.json` in its data) | the tiles of these gates are transparent in the game: the player does not see them, even if the gate is open; the public site shows them without an image |
| Their units | the units created by BF Revive: their files and their table rows | missing |
| Files of 16 EU units | 85 replacement files made or borrowed by BF Revive, for units whose original is lost | 8 EU Omni units stay incomplete and out of the unit batch |
| Sphere thumbnails | 7 EU item thumbnails (`sphere_thum_70_1.png`, `_70_6`, `_70_8`, `_70_9`, `sphere_thum_700032.png`, `item_thum_701006.png`, `item_thum_701045.png`) | the rows of the 49 EU spheres come from `bfmt-data` (public); these 7 items are shown without an icon |
| Their gates | the pools and backgrounds of the gates created by BF Revive | missing |
| Power rating | one rating per unit, which the public site can show on a unit's page (`BF_WEB_POWER_FILE`, optional) | nothing is shown; no other page changes |

Our overlay batches (units, "New Heroes" gate, Bazaar of the EU units and of the spheres) were made with these files: they are not published, and are rebuilt from the public layers (§ 3.2).

### 2.2 What the server does when a file is missing

- **A missing image**: the server returns an empty replacement image (transparent PNG of 2 × 2 pixels, 200). The client caches it under that name and no longer requests it. Since extension X25, once the file is added, the next reload of the game files finds it again (every 10 minutes, or at once with "Reload the game files now"), and 5 minutes later a row of `F_RELOAD_FILE_MST` tells the phones to delete their copy: the real image arrives at the next launch of the game (two launches without the rebuilt client). With `BF_PLACEHOLDER_REPAIR=false`, a file added later is only seen under a new name, or after clearing the game's cache.
- **Another missing file** (frame layout or animation CSV, layout): the server returns 404.
  - Outside the full download, the client shows "Error occurred during download". "OK" retries the request, endlessly.
  - In the full download (Settings › Downloadable content), the percentage freezes.
- **A unit published to the client without its files**: the same errors as soon as it is shown, at the gate, at the Bazaar or in the full download.
  - The server does not check the files of a unit that a batch publishes. It is the batch builder, `scripts/units_archive.py`, that keeps a unit only if **all** its files are served: sprite sheet, frame layout, animations, three artworks.
  - A unit without artwork is therefore never published, provided the batch is rebuilt with the layers one really has. Never import a unit batch made for other layers.
- **The public site**: without artwork, the page shows the battle sprite; without animation files, it shows the page without animation; without `power.json`, nothing is shown.

## 3. Rebuilding the public data

Allow about 10 GB of free space, and a few hours for the downloads. The scripts' output directories must be **new**: change the date (`YYYY-MM-DD`) on each run.

This walkthrough follows our scripts and their documentation. It has not yet been replayed end to end on a fresh machine. Sorting BF-Legacy onto an empty first layer was tried on 2026-11-15: 1,230 useful files, of which 368 EU versions placed under their base name, and 499 PNGs still to fetch through Git LFS.

### 3.1 The base game: the C++ server's content

```bash
# Pinned repositories: C++ server, its data, MST tables, extractions, gists, BF-Legacy (partial clone)
scripts/tools.sh bash scripts/fetch-data.sh clone
# CDN dump (2.85 GB, MD5 checked), then its extraction into data/game/assets/{content,mst}
scripts/tools.sh bash scripts/fetch-data.sh download
scripts/tools.sh bash scripts/fetch-data.sh extract
# Decoded MST tables: data/game/mst-json
scripts/tools.sh bash scripts/fetch-data.sh mstjson
# Optional: the two wiki exports (134 MB)
scripts/tools.sh bash scripts/fetch-data.sh wiki
```

- `fetch-data.sh all` chains `clone`, `download`, `extract`, `mstjson` and `recovered`.
  - `recovered` copies the files stored in `data/game/recovered/<source>/content/` over the dump. A public rebuild has none: the step does nothing.
- Place the two APKs: the Global one at the root of the repository, the EU one in `eu-version/` (§ 1.6, § 1.7).

At this point, the server has everything it needs to start and serve the C++ server's game. The four roots are:

| Server root | Directory |
|---|---|
| `game_content` | `data/game/assets` |
| `mst` | `data/game/mst-json` |
| `archive` | `data/sources/bf-private-server-data/archive` |
| `system` | `upstream/bf-private-server/server/deploy/system` |

What is missing is then what the dump lacks: unit files, a few files from § 2.1.

### 3.2 The public additions: BF-Legacy layer and overlay batches

These steps add files and batches to import in the admin (**Overlay › Import**, [web/overlay.md](web/overlay.md)). They are done in this order. Layers built before 2026-12-06 keep their old names (directories under `data/game/couches/` such as `combats-origine-…`, `unites-…`, `langue-fr-…`; files such as `lot-2-combats.json`, `IA-RAPPROCHEMENT.tsv`, `TRI.tsv`, `colonne_fr.tsv`, with French headers and values) and are still read by the scripts, the Go tests and the flows.

**1. The BF-Legacy layer.** `bflegacy_layer.py` leaves out what a first layer, served before it, already has. Without another layer, give it an empty directory. It is local code: it makes no request.

```bash
mkdir -p data/game/layers/empty data/sources/BF-Legacy-lfs/unit/img
docker create --name bflegacy-layer -v "$PWD/data:/data" bf-tools:phase0 \
    timeout 600 python3 -I /opt/bflegacy_layer.py /data/sources/BF-Legacy/Assets/BF_Assets/content/unit \
    /data/game/assets/content /data/game/mst-json /data/game/layers/bflegacy-YYYY-MM-DD \
    /data/sources/BF-Legacy-lfs/unit /data/game/layers/empty 9404de3a5720030c722313abdcc2c9ac2dcba9bf
docker cp scripts/bflegacy_layer.py bflegacy-layer:/opt/bflegacy_layer.py
docker start -a bflegacy-layer; docker rm bflegacy-layer
```

This first run writes the list of useful PNGs that the clone only has as pointers, on the line "to fetch with Git LFS (useful)" (rows `useful` of its `SORT.tsv`). Copy these names into a file, one per line, for example `data/sources/BF-Legacy-lfs/to-fetch.txt`. Then fetch these PNGs and redo the sort into a new directory:

```bash
scripts/tools.sh python3 -I scripts/lfs_fetch.py --repo https://github.com/MastroCaleb/BF-Legacy.git \
    --pointers /data/sources/BF-Legacy/Assets/BF_Assets/content/unit/img \
    --names /data/sources/BF-Legacy-lfs/to-fetch.txt --out /data/sources/BF-Legacy-lfs/unit/img
# then the docker create command above, with the layer bflegacy-YYYY-MM-DD-2
```

The layer is served **before** the dump: `BF_ASSETS_DIRS=<layer>:<dump>`. The first root that has a file wins. It counts as one more `content/` directory; on S3, it is a prefix of the bucket (`couches/bflegacy-YYYY-MM-DD`).

**2. The original battles**, converted into hand-made battles (2014 dumps, gists). Output: `batch-1-ai.json` (the AIs), `batch-2-fights.json` (7 battles) and `batch-3-fights-to-check.json`.

```bash
L=/data/game/layers/fights-origin-YYYY-MM-DD
scripts/tools.sh python3 -I scripts/fights_origin.py --dumps /data/sources/bravefrontier_data \
    --gists /data/sources/gists --archive /data/sources/bf-private-server-data/archive \
    --mst /data/game/mst-json --sources-env /repo/scripts/sources.env --out $L
```

**3. The original raids**: the 6 quests and the loot of 98 bosses. `--with` carries over the battles' AIs, because the import replaces the AI file.

```bash
scripts/tools.sh python3 -I scripts/raids_origin.py --dumps /data/sources/bravefrontier_data \
    --gists /data/sources/gists --archive /data/sources/bf-private-server-data/archive \
    --mst /data/game/mst-json --sources-env /repo/scripts/sources.env \
    --with /data/game/layers/fights-origin-YYYY-MM-DD/server/archive/ai.json \
    --out /data/game/layers/raids-origin-YYYY-MM-DD
```

**4. The original AI (2017 table)**, matched to the archive's monsters. `--with` carries over the raids' AIs.

```bash
scripts/tools.sh python3 -I scripts/ai_matching.py --table /data/sources/bravefrontier_data/ai.json \
    --archive /data/sources/bf-private-server-data/archive --jp-info /data/sources/bravefrontier_data/jp/info.json \
    --gists /data/sources/gists --with /data/game/layers/raids-origin-YYYY-MM-DD/batch-1-ai.json \
    --out /data/game/layers/ai-origin-YYYY-MM-DD
```

Import:
- `ai-origin…/batch-1-ai.json`, which holds the AIs of the battles and of the raids, then **restart**;
- `fights-origin…/batch-2-fights.json`;
- `raids-origin…/batch-2-raids.json`, then **restart**.

The server extensions that read these batches are described in [intended-deviations.md](intended-deviations.md) (X8 and X11).

**5. The units.** First the SP enhancements of the EU Omnis, from `bfmt-data`. Then the batch, with **only** the layer you have:

```bash
L=data/game/layers/units-YYYY-MM-DD; mkdir -p $L/omni
scripts/tools.sh python3 -I scripts/units_sp.py --sort --unit 750257 --unit 730237 \
    --name omni-sp.json --out $L/omni          # add one --unit per EU Omni to try
scripts/tools.sh python3 -I scripts/units_archive.py --out $L --name batch-units.json \
    --layer data/game/layers/bflegacy-YYYY-MM-DD-2 --with $L/omni/omni-sp.json --known
```

- `--layer` is required: name only the layers you serve.
- The batch keeps only the units whose files are all served (§ 2.2). It will hold fewer than ours.
- The EU Omnis to try are given one by one (`--unit`).
- Import: `batch-units.json`, then **restart**. The client downloads its tables again at the next login.

**6. The gate and the Bazaar of the new units.** `scripts/obtain.py --units <units batch> --out <new directory>` writes `batch-1-gate.json` ("Rare Summon: New Heroes") and `batch-2-bazaar.json` (the EU units in the Frontier Rift Bazaar). Import them, then **restart**.

For the gate's image, `scripts/obtain_image.py` composes the tile and the background with five unit artworks, looked up in the layers named by `--layer` (required), then in the dump (`--dump`). If one is missing, choose other units (at the top of the script). Without an image, the tile stays transparent.

**7. The French column** (optional), for `BF_LANGUAGES=…,fr` and `patch-apk.sh --language`:

```bash
scripts/tools.sh python3 -I scripts/language_fr.py --out /data/game/layers/language-fr-YYYY-MM-DD
```

The script requires `data/sources/eu-forum/textes_fr.tsv` (§ 1.8), which the repository cannot rebuild: see § 3.3. Output:
- `client_texts.json`, to import;
- `apk/text_local.csv` and `apk/fr_*.png`, for the APK patch (`BF_LANGUAGE_FR=/data/game/layers/language-fr-YYYY-MM-DD/apk`; without it, `patch-apk.sh` takes the newest `language-fr-*` layer of `data/game/layers/`, or `langue-fr-*` of `data/game/couches/`, that holds `apk/text_local.csv`).

**8. The translated content** (optional): units, skills, items, quests, story and monsters in French, on top of a French batch in service. `scripts/content_fr.py` never replaces a French text of that batch; a text that only repeats the English, such as a skill name the forum left in English, counts as untranslated:

```bash
W=/data/translation/fr; B=/data/game/layers/language-fr-YYYY-MM-DD
scripts/tools.sh python3 -I scripts/content_fr.py segments --base $B --work $W     # what is still in English, with context
scripts/tools.sh python3 -I scripts/content_fr.py candidates --base $B --work $W   # glossary and skill-formula candidates
scripts/tools.sh python3 -I scripts/content_fr.py check --base $B --work $W <translations.tsv>...
scripts/tools.sh python3 -I scripts/content_fr.py build --base $B --work $W --out /data/game/layers/language-fr-YYYY-MM-DD2 \
    --typography <translations.tsv>...
```

- `segments` writes one line per content key still in English: its kind, its group (the evolution line of a unit), the Global's Spanish and Portuguese, the Japanese original of the datamine (`bravefrontier_data`, § 1.4) and the width of the English in the game's font.
- The translations (`file`, `key`, `english`, `french`, `state`, …), the glossary and the skill formulas (`<work>/rules/`) are working files, kept with the data, not in the repository.
- `check` and `build` check each text: the game's English, the same placeholders, numbers and edges, the font's characters, the approved glossary terms. `build` stops on an error and writes a new batch: `client_texts/` (one file per dictionary, and `server.json`), `overlay-import.json` (all of them in one file for Overlay › Import, at most 16 MiB; past that it is not written, and `REPORT.md` says how to send the folder), `REPORT.md` and `MANIFEST` (the sha256 of each file). `--layout single` writes one `client_texts.json` instead. `--base` takes a batch of either layout.
- `--added <tsv>` (columns `file`, `key`, `english`; the option may be repeated) gives keys no dictionary has, such as the comments of a unit the client knows only in Japanese: `build` adds their English to the batch's `added` section, and their French is checked against it.
  - The same way translates what has no key at all and so shows the text of its table, in English: the units, skills and items the server publishes to the client (`server/client_units.json`), the missions and dungeons added to the server tables, the names of monsters and the lines bosses show in battle, the achievements, trade offers and summon tickets, the Grand Quest texts. The client builds the key from the row's id (`MST_UNIT_<id>_NAME`, `MST_SKILLS_<id>_DESCRIPTION`, `MST_ACHIEVEMENT_SUBJECT_…`) and looks it up in one table shared by every dictionary, so an added key works from any dictionary file.
  - `packets --segments <tsv> --units <tsv> --added <tsv>`, `merge` (which reads the set's `added.tsv`) and `expand --segments <tsv>` run the usual chain on such keys.
  - `check --fit` and `merge --fit` refuse a unit name wider than the line of its sheet and a sphere's short description of more than five lines, measured as `build` writes them.
- The French fan wikis (§ 1.9) give a first translation file for the unit texts:

  ```bash
  scripts/tools.sh python3 -I scripts/frwiki.py fetch --cdx /data/sources/frwiki/cdx-wikia.txt --out /data/sources/frwiki/wikia
  scripts/tools.sh python3 -I scripts/frwiki.py parse --out /data/sources/frwiki/wikia
  scripts/tools.sh python3 -I scripts/frwiki.py match --base $B --site /data/sources/frwiki/wikia [--site …/fandom]
  ```

  `match` writes `<work>/wiki/units.tsv` (origin `wiki`, state `to_review`), the comparison with the batch and with the forum texts, and a report. The texts are fitted to the game's English: edge spaces, the lore's `<br>` placed at the nearest sentence end, and a doubt when the numbers differ.
- The server reads at most 200,000 texts and 20,000 added keys, in files of 16 MiB (32 for a single `client_texts.json`; a server older than 2026-12-24 ignores `client_texts/`: [intended-deviations.md](intended-deviations.md#x13-client-texts-per-language-serverclient_textsjson-multilingual-batch-b3-2026-11-13), X13).
- Before importing a batch, a real startup can try it: `BF_GO_COPY=1 GO_DOCKER_ARGS="-e BF_CLIENT_TEXTS_BATCH=<batch, path from the root>" scripts/go.sh test ./internal/overlay -run TestClientTextsFilesLikeBoot -v` (the batch's folder; or the `client_texts.json` of a single-file batch, which is then also tried split by dictionary, and must give the same dictionaries).
  - With `-e BF_CLIENT_TEXTS_PREVIOUS=<batch the players hold, named the same way>` the test starts that batch first, then the new one on the record of the numbers the first was published under, as a server does that goes from one to the other. It fails on a dictionary whose content changes while its number stays: the game downloads a dictionary only when it has no file of that number, so these players would keep the old file. Since 2026-12-25 the server keeps that record itself (`server/.client_texts_versions.json`, [intended-deviations.md](intended-deviations.md#x13-client-texts-per-language-serverclient_textsjson-multilingual-batch-b3-2026-11-13), X13) and a changed dictionary always takes a new number; a server that gets this rule must start once on the batch the players hold before the new batch is brought, to record the numbers in service (its log then says `forge: numbers of 103 dictionaries recorded in server/.client_texts_versions.json`); before, it kept its number once in a thousand (seen on the emulator on 2026-12-25: `sgtext_frontierHunterReward`, number 69 before and after).

### 3.3 What is missing to chain the steps

| Step | What is missing | Proposal |
|---|---|---|
| French texts from the forum (§ 1.8) | the Wayback Machine chain → `textes_fr.tsv`: the research scripts were not kept in the repository | **(a)** a `--sans-forum` option of `language_fr.py`: the EU APK's interface alone, the forum rules skipped (small change); **(b)** a script `eu_forum.py`: CDX index of the French sections, first pages of the team's threads, matching to the Global keys, with trust rules (only threads of the gumi Europe team; same figures and same templates as the English) (large: to be written separately) |
| French column like ours | our proofreading decisions, the translation of the interface and that of the content (glossary, skill formulas, translations) are working files, kept with our data | without them, `language_fr.py` only places the official French and `content_fr.py` has nothing to place; the rest stays in English |
| English texts of the Japanese skills, extra skills | `--texts` and `--es` of `units_archive.py` take files made by hand for our batch, kept with our data | without them, these texts stay in Japanese, and these skills at zero |
| Artwork frames | the recomputation of the frames of the artworks coming from the layers was done by working scripts, kept outside the repository | to be taken up in a script `scripts/cadres.py` (what the server does with the frames: [intended-deviations.md](intended-deviations.md), X9); without it, some EU artworks are badly framed (character cut off, too small) |
| EU sphere rows | the script that writes the 49 `item_mst` rows from `bfmt-data/eu` is also a working file | to be taken up in `scripts/`; public source, no difficulty |
| Image of the "New Heroes" gate | the five units of the image are written at the top of the script (§ 3.2, step 6) | pass them as arguments |
| A single tree for production | `scripts/prod-data.sh` merges the roots of a running server (`BF_PROD_SOURCE`, [production-data.md](production-data.md)) | start the server with its roots first, or load each root under its prefix ([installation.md](installation.md#5-loading-the-data)) |

## 4. See also

- [installation.md](installation.md): install the server and load this data into it;
- [intended-deviations.md](intended-deviations.md): what the server adds to read this data (extensions X8 to X14);
- [web/overlay.md](web/overlay.md): importing the batches in the admin;
- `NOTICE`: the server's lineage and the licences.
