#!/usr/bin/env python3
"""Production data: the flat tree of bf-dev's game files (docs/production-data.md).

Run by scripts/prod-data.sh in the tools container (bf-tools:phase0), never on the host.

  prod_data.py plan  --config <json> --host <repository on the host> --repo /repo
      reads bf-dev's configuration (output of "docker inspect" of the container, or of
      "docker compose config --format json") and writes, as KEY=value lines, what the
      shell script must mount: the overlay volume (OVERLAY_VOLUME=…).

  prod_data.py merge --config <json> --host <…> --repo /repo
                         --out /out/brave-frontier-data --report /out/BUILD.txt
                         --manifest /out/MANIFEST.tsv
      builds the tree (the overlay is already copied into it by a tar stream), its manifest
      (header "path size sha256"; "chemin taille sha256" before 2026-12-06) and the build report.

  prod_data.py checkzip --zip <bundle> --manifest /out/MANIFEST.tsv --report /out/BUILD.txt
      reads every entry of the zip bundle and compares it with the manifest; exit code 1 on any
      difference. The manifest takes its checksums from the bytes read at the source while the
      tree is written (those of the overlay, from its copy): an entry that matches went to the
      tree and into the zip undamaged.

The tree keeps the server's paths under BF_BASE_DIR (/data, or the root of the bucket):
  game_content/  the roots of BF_ASSETS_DIRS merged (content/ and mst/ of each one);
  mst/, archive/, system/  BF_MST_ROOT, BF_ARCHIVE_ROOT, BF_SYSTEM_ROOT;
  balance/  BF_BALANCE_ROOT (copied beforehand, by the shell script);
  extras/power.json  BF_WEB_POWER_FILE.

Merge, the server's rule (internal/content, internal/server/bf_web_controller.go):
  - exact path: the first root that has the file wins. Path comparison
    ignores case, like the host disk (APFS) that bf-dev mounts: a root that has
    content/a/B.png hides content/a/b.png of a later root;
  - lookup by name (content/ only): the first root, then the walk order
    (directories sorted byte by byte, depth first). A single root changes this order:
    the report compares, name by name, the file bf-dev serves and the one the tree serves;
  - only content/ and mst/ of a root are served; the rest (MANIFEST.*, REPORT.md, SORT.tsv,
    ANIMATIONS.txt, batch-*.json, and MANIFESTE.*, RAPPORT.md, TRI.tsv, lot-*.json of the layers
    built before 2026-12-06, power.json, .ok) is a work file;
  - .DS_Store (the host's Finder) is not game data: skipped; the server then answers
    an empty 200 when it is requested (internal/content, rule 4).
"""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import posixpath
import stat
import sys
import zipfile
import zlib
from collections import defaultdict

JUNK_NAMES = {".ds_store", "thumbs.db"}
SERVED_DIRS = ("content", "mst")
BUF = 1 << 20


# ---------------------------------------------------------------- bf-dev configuration

class Config:
    """The server's environment and mounts, read from docker inspect or compose config."""

    def __init__(self, raw, host: str, repo: str):
        self.host = host.rstrip("/")
        self.repo = repo.rstrip("/")
        self.env: dict[str, str] = {}
        self.mounts: list[dict] = []  # {type, source, dest, name}
        self.source = ""
        if isinstance(raw, list):  # docker inspect
            c = raw[0]
            self.source = "docker inspect " + c.get("Name", "").lstrip("/")
            for kv in c["Config"].get("Env") or []:
                k, _, v = kv.partition("=")
                self.env[k] = v
            for m in c.get("Mounts") or []:
                self.mounts.append({"type": m["Type"], "source": m.get("Source", ""),
                                    "dest": m["Destination"], "name": m.get("Name", "")})
        else:  # docker compose config --format json
            svc = raw["services"]["bfserver"]
            self.source = "docker compose config (project " + raw.get("name", "") + ")"
            env = svc.get("environment") or {}
            if isinstance(env, list):
                env = dict(kv.partition("=")[::2] for kv in env)
            self.env = {k: ("" if v is None else str(v)) for k, v in env.items()}
            for v in svc.get("volumes") or []:
                name = ""
                if v["type"] == "volume":
                    top = (raw.get("volumes") or {}).get(v["source"]) or {}
                    name = top.get("name") or (raw.get("name", "") + "_" + v["source"])
                self.mounts.append({"type": v["type"], "source": v.get("source", ""),
                                    "dest": v["target"], "name": name})
        if self.env.get("BF_STORAGE", "local") not in ("", "local"):
            raise SystemExit("bf-dev is not on BF_STORAGE=local: case not handled")
        self.base = self.env.get("BF_BASE_DIR") or "/data"

    def abs_path(self, p: str) -> str:
        """A server path, relative to BF_BASE_DIR if it does not start with "/"."""
        if not p.startswith("/"):
            p = posixpath.join(self.base, p)
        return posixpath.normpath(p)

    def setting(self, key: str, default: str) -> str:
        v = self.env.get(key, "")
        return v if v != "" else default

    def mount_for(self, p: str) -> tuple[dict, str]:
        best = None
        for m in self.mounts:
            d = m["dest"].rstrip("/")
            if p == d or p.startswith(d + "/"):
                if best is None or len(d) > len(best["dest"].rstrip("/")):
                    best = m
        if best is None:
            raise SystemExit(f"{p}: no bf-dev mount carries it")
        return best, p[len(best["dest"].rstrip("/")):].lstrip("/")

    def host_of(self, p: str) -> str:
        """The host path of a server path carried by a bind mount."""
        m, rest = self.mount_for(p)
        if m["type"] != "bind":
            raise SystemExit(f"{p}: {m['type']} mount, a host directory expected")
        src = m["source"]
        if src.startswith("/host_mnt/"):  # Docker Desktop
            src = src[len("/host_mnt"):]
        return posixpath.join(src, rest) if rest else src

    def in_repo(self, p: str) -> tuple[str, str]:
        """(path in the container, path relative to the repository) of a server path."""
        h = self.host_of(p)
        if not h.startswith(self.host + "/"):
            raise SystemExit(f"{p} -> {h}: outside the repository, case not handled")
        rel = h[len(self.host) + 1:]
        return posixpath.join(self.repo, rel), rel


SEPARATOR = "-----HOST-LIST-----"
HOST_LISTING: dict[str, tuple[int, int]] | None = None  # path relative to the repository -> (size, date)


def load_config(args) -> Config:
    """--config -: on standard input (the shell script never writes it to disk). After
    a SEPARATOR line, the host's view: "size date path relative to the repository" per file."""
    global HOST_LISTING
    if args.config == "-":
        text = sys.stdin.read()
    else:
        with open(args.config, encoding="utf-8") as f:
            text = f.read()
    cfg_text, sep, listing = text.partition("\n" + SEPARATOR + "\n")
    if sep:
        HOST_LISTING = {}
        for line in listing.splitlines():
            if line.strip():
                size, mtime, path = line.split(" ", 2)
                HOST_LISTING[posixpath.normpath(path)] = (int(size), int(mtime))
    return Config(json.loads(cfg_text), args.host, args.repo)


def balance_mount(cfg: Config):
    b = cfg.env.get("BF_BALANCE_ROOT", "")
    if b == "":
        return None, None
    p = cfg.abs_path(b)
    m, rest = cfg.mount_for(p)
    return p, (m, rest)


# ---------------------------------------------------------------- walks and copies

def walk_key(rel: str):
    """filepath.WalkDir order: components sorted byte by byte, depth first."""
    return tuple(c.encode("utf-8", "surrogateescape") for c in rel.split("/"))


def list_files(base: str) -> list[str]:
    """The files under base, relative ("/" separator), sorted like WalkDir."""
    out = []
    for dirpath, dirnames, filenames in os.walk(base):
        for name in filenames:
            full = os.path.join(dirpath, name)
            st = os.lstat(full)
            if stat.S_ISLNK(st.st_mode):
                raise SystemExit(f"{full}: symbolic link, case not handled")
            if stat.S_ISREG(st.st_mode):
                out.append(os.path.relpath(full, base).replace(os.sep, "/"))
    out.sort(key=walk_key)
    return out


def sha256_file(p: str) -> str:
    h = hashlib.sha256()
    with open(p, "rb") as f:
        while True:
            b = f.read(BUF)
            if not b:
                return h.hexdigest()
            h.update(b)


def copy_hash(src: str, dst: str) -> tuple[int, str]:
    """Copies src to dst (modification date kept, 0644); returns (size, sha256)."""
    os.makedirs(os.path.dirname(dst), exist_ok=True)
    h = hashlib.sha256()
    n = 0
    with open(src, "rb") as fi, open(dst, "xb") as fo:
        while True:
            b = fi.read(BUF)
            if not b:
                break
            h.update(b)
            fo.write(b)
            n += len(b)
    st = os.stat(src)
    os.chmod(dst, 0o644)
    os.utime(dst, ns=(st.st_atime_ns, st.st_mtime_ns))
    return n, h.hexdigest()


# ---------------------------------------------------------------- steps

def sources(cfg: Config):
    """The sources read in the repository: [(key, path in the container, path relative to the repository)].
    Content roots: only their content/ and mst/ directories (the rest is never served)."""
    out = []
    for r in cfg.setting("BF_ASSETS_DIRS", "/data/game_content").split(":"):
        if r:
            c, rel = cfg.in_repo(cfg.abs_path(r))
            out.append(("racine", c, rel))
    for key, default in (("BF_MST_ROOT", "/data/mst"), ("BF_ARCHIVE_ROOT", "/data/archive"),
                         ("BF_SYSTEM_ROOT", "/data/system")):
        c, rel = cfg.in_repo(cfg.abs_path(cfg.setting(key, default)))
        out.append(("dossier", c, rel))
    pw = cfg.env.get("BF_WEB_POWER_FILE", "")
    if pw:
        c, rel = cfg.in_repo(cfg.abs_path(pw))
        out.append(("fichier", c, rel))
    return out


def check_host_view(cfg: Config, say) -> int:
    """Compares the container's view (Docker Desktop mounts) with the host's: under load, the
    virtual machine may serve a stale view (new file missing, old content). Returns the
    number of differences."""
    if HOST_LISTING is None:
        say("Host view: not provided, no check of the mounts")
        return 0
    seen: dict[str, tuple[int, int]] = {}
    for kind, c, rel in sources(cfg):
        if kind == "fichier":
            if os.path.isfile(c):
                st = os.stat(c)
                seen[posixpath.normpath(rel)] = (st.st_size, int(st.st_mtime))
            continue
        subdirs = SERVED_DIRS if kind == "racine" else ("",)
        for sub in subdirs:
            base = os.path.join(c, sub) if sub else c
            if not os.path.isdir(base):
                continue
            for f in list_files(base):
                st = os.stat(os.path.join(base, f))
                key = posixpath.normpath(posixpath.join(rel, sub, f) if sub else posixpath.join(rel, f))
                seen[key] = (st.st_size, int(st.st_mtime))
    diffs = []
    for p in sorted(set(HOST_LISTING) | set(seen)):
        h, v = HOST_LISTING.get(p), seen.get(p)
        if h == v:
            continue
        if v is None:
            diffs.append(f"{p}: on the host, missing from the container's view")
        elif h is None:
            diffs.append(f"{p}: seen by the container, missing from the host")
        else:
            diffs.append(f"{p}: host {h[0]} bytes (date {h[1]}), container {v[0]} bytes (date {v[1]})")
    say(f"Host view: {len(HOST_LISTING)} files, container view: {len(seen)}, differences: {len(diffs)}")
    for d in diffs[:20]:
        say("  " + d)
    if diffs:
        say("  stale Docker Desktop mount: restart Docker Desktop, then start again")
    return len(diffs)


def cmd_plan(args):
    cfg = load_config(args)
    for kind, _, rel in sources(cfg):
        if kind == "racine":
            for sub in SERVED_DIRS:
                print("LIST=" + posixpath.join(rel, sub))
        else:
            print("LIST=" + rel)
    p, mr = balance_mount(cfg)
    if p is None:
        print("OVERLAY_VOLUME=")
        print("OVERLAY_DIR=")
        return
    m, rest = mr
    if m["type"] == "volume":
        print("OVERLAY_VOLUME=" + m["name"])
        print("OVERLAY_DIR=" + rest)
    else:
        _, rel = cfg.in_repo(p)
        print("OVERLAY_VOLUME=")
        print("OVERLAY_DIR=" + rel)


def cmd_merge(args, dry=False):
    """The merge; dry ("analyze" step): all the checks, without copying or writing anything."""
    cfg = load_config(args)
    out = args.out or "/nulle-part"
    report: list[str] = []

    def say(line=""):
        report.append(line)
        print(line, flush=True)

    manifest: dict[str, tuple[int, str]] = {}

    say("Production data: building the tree")
    say(f"Configuration read: {cfg.source}")
    if check_host_view(cfg, say):
        raise SystemExit(5)
    say("")

    # -- content roots, in BF_ASSETS_DIRS order
    roots_srv = [cfg.abs_path(r) for r in cfg.setting("BF_ASSETS_DIRS", "/data/game_content").split(":") if r]
    roots = []
    for r in roots_srv:
        c, rel = cfg.in_repo(r)
        roots.append((r, c, rel))
    say(f"BF_ASSETS_DIRS: {len(roots)} roots, the first one wins")
    for i, (r, _, rel) in enumerate(roots):
        say(f"  {i + 1}. {r}  <-  {rel}")
    say("")

    files: list[list[str]] = []      # per root: paths relative to the root (content/…, mst/…)
    work: list[tuple[int, str]] = []  # skipped work files
    junk: list[tuple[int, str]] = []  # .DS_Store, Thumbs.db
    for i, (_, c, _) in enumerate(roots):
        mine = []
        for rel in list_files(c):
            top = rel.split("/", 1)[0]
            if top not in SERVED_DIRS or "/" not in rel:
                work.append((i, rel))
            elif posixpath.basename(rel).lower() in JUNK_NAMES:
                junk.append((i, rel))
            else:
                mine.append(rel)
        files.append(mine)

    # -- bf-dev's by-name index (all roots, .DS_Store included: the server indexes it)
    def by_name(lists):
        idx = {}
        for i, lst in lists:
            for rel in lst:
                if not rel.startswith("content/"):
                    continue
                k = posixpath.basename(rel).lower()
                if k not in idx:
                    idx[k] = (i, rel)
        return idx

    full_lists = []
    for i, (_, c, _) in enumerate(roots):
        lst = [rel for rel in files[i]] + [rel for (j, rel) in junk if j == i]
        lst.sort(key=walk_key)
        full_lists.append((i, lst))
    idx_dev = by_name(full_lists)

    # -- merge: exact path, case ignored, the first root wins
    win: dict[str, tuple[int, str]] = {}
    hidden: list[tuple[str, int, int, str]] = []  # (path, hidden root, winning root, winning path)
    for i, lst in enumerate(files):
        for rel in lst:
            k = rel.lower()
            if k in win:
                hidden.append((rel, i, win[k][0], win[k][1]))
            else:
                win[k] = (i, rel)

    # -- directory case: a single spelling per directory in the tree
    dir_case: dict[str, set[str]] = defaultdict(set)
    for (i, rel) in win.values():
        parts = rel.split("/")[:-1]
        for n in range(1, len(parts) + 1):
            d = "/".join(parts[:n])
            dir_case[d.lower()].add(d)
    case_conflicts = {k: v for k, v in dir_case.items() if len(v) > 1}
    if case_conflicts:
        say("STOP: a directory has several spellings depending on the root (the host disk treats them as the same):")
        for k, v in sorted(case_conflicts.items()):
            say("  " + " | ".join(sorted(v)))
        raise SystemExit(3)

    merged = sorted((rel for (_, rel) in win.values()), key=walk_key)
    origin = {rel: i for (i, rel) in win.values()}
    idx_prod = by_name([(0, merged)])

    # -- comparison of the by-name indexes
    name_diff = []
    for k, (i, rel) in idx_dev.items():
        p = idx_prod.get(k)
        if p is None:
            name_diff.append((k, (i, rel), None))
            continue
        prel = p[1]
        if origin.get(prel) == i and prel == rel:
            continue
        name_diff.append((k, (i, rel), (origin.get(prel), prel)))
    extra_names = [k for k in idx_prod if k not in idx_dev]

    # -- copy of game_content
    gc = os.path.join(out, "game_content")
    if not dry:
        os.makedirs(gc, exist_ok=False)
    total = 0
    per_root = [0] * len(roots)
    for n, rel in enumerate(merged, 1):
        i = origin[rel]
        src = os.path.join(roots[i][1], rel)
        if dry:
            size = os.path.getsize(src)
        else:
            size, digest = copy_hash(src, os.path.join(gc, rel))
            manifest["game_content/" + rel] = (size, digest)
        total += size
        per_root[i] += 1
        if n % 10000 == 0 and not dry:
            print(f"  … {n}/{len(merged)} files copied", flush=True)

    say(f"game_content/: {len(merged)} files, {total} bytes")
    for i, (r, _, rel) in enumerate(roots):
        say(f"  {per_root[i]:6d} from {rel}  ({len(files[i])} served by the root, "
            f"{len(files[i]) - per_root[i]} hidden by an earlier root)")
    say("")

    say(f"Paths hidden by an earlier root (same path, case ignored): {len(hidden)}")
    for rel, i, j, wrel in hidden:
        a = sha256_file(os.path.join(roots[i][1], rel))
        b = sha256_file(os.path.join(roots[j][1], wrel))
        same = "identical" if a == b else "different"
        casse = "" if rel == wrel else f" (winning spelling {wrel})"
        say(f"  {rel}: {roots[i][2]} hidden by {roots[j][2]}, content {same}{casse}")
    say("")

    say(f"Work files skipped (outside content/ and mst/): {len(work)}")
    for i, rel in work:
        say(f"  {roots[i][2]}/{rel}")
    say(f"Finder files skipped (.DS_Store, Thumbs.db): {len(junk)}")
    for i, rel in junk:
        say(f"  {roots[i][2]}/{rel}")
    say("")

    say(f"By-name index (content/): bf-dev {len(idx_dev)} names, tree {len(idx_prod)} names")
    junk_names = {posixpath.basename(rel).lower() for (_, rel) in junk}
    real_diff = []
    for k, dev, prod in name_diff:
        if prod is None:
            why = "skipped (Finder)" if k in junk_names else "missing from the tree"
            say(f"  {k}: bf-dev serves {roots[dev[0]][2]}/{dev[1]}; the tree no longer has it, {why}")
            if k not in junk_names:
                real_diff.append(k)
            continue
        a = sha256_file(os.path.join(roots[dev[0]][1], dev[1]))
        b = sha256_file(os.path.join(roots[prod[0]][1], prod[1]))
        same = a == b
        say(f"  {k}: bf-dev serves {roots[dev[0]][2]}/{dev[1]}, the tree {prod[1]} "
            f"({'same bytes' if same else 'OTHER BYTES'})")
        if not same:
            real_diff.append(k)
    for k in extra_names:
        say(f"  {k}: extra name in the tree")
        real_diff.append(k)
    say(f"  differences in bytes served by the by-name lookup: {len(real_diff)}")
    say("")

    # -- tables, archives, system
    for key, default, name in (("BF_MST_ROOT", "/data/mst", "mst"),
                               ("BF_ARCHIVE_ROOT", "/data/archive", "archive"),
                               ("BF_SYSTEM_ROOT", "/data/system", "system")):
        srv = cfg.abs_path(cfg.setting(key, default))
        c, rel = cfg.in_repo(srv)
        n = size_sum = 0
        skipped = []
        for f in list_files(c):
            if posixpath.basename(f).lower() in JUNK_NAMES:
                skipped.append(f)
                continue
            if dry:
                size = os.path.getsize(os.path.join(c, f))
            else:
                size, digest = copy_hash(os.path.join(c, f), os.path.join(out, name, f))
                manifest[name + "/" + f] = (size, digest)
            n += 1
            size_sum += size
        say(f"{name}/: {n} files, {size_sum} bytes  <-  {key}={srv} ({rel})"
            + (f"; skipped: {', '.join(skipped)}" if skipped else ""))

    # -- overlay, already copied by a tar stream
    bp, mr = balance_mount(cfg)
    bdir = os.path.join(out, "balance")
    if bp is None:
        say("balance/: BF_BALANCE_ROOT empty in bf-dev, nothing")
    elif dry:
        say(f"balance/: BF_BALANCE_ROOT={bp} (copied by a tar stream during the build)")
    else:
        m, _ = mr
        src = ("volume " + m["name"]) if m["type"] == "volume" else m["source"]
        n = size_sum = 0
        for f in list_files(bdir):
            p = os.path.join(bdir, f)
            os.chmod(p, 0o644)
            size, digest = os.path.getsize(p), sha256_file(p)
            manifest["balance/" + f] = (size, digest)
            n += 1
            size_sum += size
        say(f"balance/: {n} files, {size_sum} bytes  <-  BF_BALANCE_ROOT={bp} ({src}, read-only tar stream)")

    # -- power.json
    pw = cfg.env.get("BF_WEB_POWER_FILE", "")
    if pw:
        srv = cfg.abs_path(pw)
        c, rel = cfg.in_repo(srv)
        if dry:
            size = os.path.getsize(c)
        else:
            size, digest = copy_hash(c, os.path.join(out, "extras", "power.json"))
            manifest["extras/power.json"] = (size, digest)
        say(f"extras/power.json: {size} bytes  <-  BF_WEB_POWER_FILE={srv} ({rel})")
    else:
        say("extras/: BF_WEB_POWER_FILE empty in bf-dev, nothing")
    say("")

    # -- checks of the special cases of the first root and of ./game_content
    say("Checks:")
    tables = [rel for rel in merged if rel.startswith("content/") and rel.count("/") == 2
              and rel.endswith("/manifest.json")]
    say(f"  MST tables published by hand (content/<TABLE>/manifest.json): {len(tables)}"
        + (" " + ", ".join(tables) if tables else ""))
    parts_in_content = [rel for rel in merged if rel.startswith("content/")
                        and posixpath.basename(rel).startswith("Ver") and rel.endswith(".dat")]
    say(f"  MST parts stored under content/ (lookup in the document root): {len(parts_in_content)}")
    dump = len(roots) - 1
    added_dungeon = [rel for rel in merged if rel.startswith("content/dungeon/") and origin[rel] != dump]
    say(f"  content/dungeon/ outside the last root (_EN banners, ./game_content): {len(added_dungeon)}")
    say("")

    # -- manifest
    if not dry:
        rows = sorted(manifest.items(), key=lambda kv: kv[0].encode("utf-8", "surrogateescape"))
        with open(args.manifest, "w", encoding="utf-8", newline="\n") as f:
            f.write("path\tsize\tsha256\n")
            for p, (size, digest) in rows:
                f.write(f"brave-frontier-data/{p}\t{size}\t{digest}\n")
        say(f"manifest: {len(rows)} files, {sum(s for s, _ in manifest.values())} bytes")

    if args.report:
        with open(args.report, "w", encoding="utf-8", newline="\n") as f:
            f.write("\n".join(report) + "\n")
    if real_diff:
        print(f"WARNING: {len(real_diff)} name(s) served differently than by bf-dev (see the report)", file=sys.stderr)
        sys.exit(4)


def zip_entry_name(info: zipfile.ZipInfo) -> str:
    """The stored name. Without the UTF-8 flag, zipfile decodes a name as cp437: undo it."""
    if info.flag_bits & 0x800:
        return info.filename
    try:
        return info.filename.encode("cp437").decode("utf-8", "surrogateescape")
    except UnicodeError:
        return info.filename


def cmd_checkzip(args):
    """Compares every entry of the zip bundle with the manifest; exits with 1 on a difference."""
    want: dict[str, tuple[int, str]] = {}
    with open(args.manifest, encoding="utf-8", errors="surrogateescape", newline="") as f:
        for line in f.read().split("\n")[1:]:
            if line:
                path, size, digest = line.split("\t")
                want[path] = (int(size), digest)
    # The two files of the bundle that the manifest does not list, and what each must hold.
    beside = {os.path.basename(args.manifest): args.manifest, os.path.basename(args.report): args.report}
    errors: list[str] = []
    seen: set[str] = set()
    try:
        z = zipfile.ZipFile(args.zip)
    except (zipfile.BadZipFile, OSError) as e:
        print(f"checkzip: {args.zip}: {e}", file=sys.stderr)
        sys.exit(1)
    with z:
        for info in z.infolist():
            name = zip_entry_name(info)
            if name in seen:
                errors.append(f"{name}: listed twice in the zip")
                continue
            seen.add(name)
            h = hashlib.sha256()
            n = 0
            try:
                # zipfile checks the CRC of the entry when the stream ends.
                with z.open(info) as f:
                    while True:
                        b = f.read(BUF)
                        if not b:
                            break
                        h.update(b)
                        n += len(b)
            except (zipfile.BadZipFile, zlib.error, EOFError, OSError) as e:
                errors.append(f"{name}: unreadable ({e})")
                continue
            if name in beside:
                if h.hexdigest() != sha256_file(beside[name]):
                    errors.append(f"{name}: differs from {beside[name]}")
            elif name not in want:
                errors.append(f"{name}: not in the manifest")
            elif (n, h.hexdigest()) != want[name]:
                errors.append(f"{name}: differs from the manifest")
    for name in sorted(set(want) | set(beside)):
        if name not in seen:
            errors.append(f"{name}: missing from the zip")
    if errors:
        for e in errors[:20]:
            print(f"checkzip: {e}", file=sys.stderr)
        print(f"checkzip: {len(errors)} difference(s) between {args.zip} and the manifest", file=sys.stderr)
        sys.exit(1)
    print(f"zip: {len(seen)} entries read, {len(want)} files identical to the manifest")


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("step", choices=("plan", "analyze", "merge", "checkzip"))
    ap.add_argument("--config")
    ap.add_argument("--host")
    ap.add_argument("--repo", default="/repo")
    ap.add_argument("--out")
    ap.add_argument("--report")
    ap.add_argument("--manifest")
    ap.add_argument("--zip")
    args = ap.parse_args()
    if args.step == "checkzip":
        if not (args.zip and args.manifest and args.report):
            ap.error("checkzip: --zip, --manifest and --report are required")
        cmd_checkzip(args)
        return
    if not (args.config and args.host):
        ap.error(f"{args.step}: --config and --host are required")
    if args.step == "plan":
        cmd_plan(args)
    elif args.step == "analyze":
        cmd_merge(args, dry=True)
    else:
        if not (args.out and args.report and args.manifest):
            ap.error("merge: --out, --report and --manifest are required")
        cmd_merge(args)


if __name__ == "__main__":
    main()
