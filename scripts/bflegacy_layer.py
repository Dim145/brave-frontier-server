#!/usr/bin/env python3
"""Sorting of the unit files of MastroCaleb/BF-Legacy and building of a content layer
(docs/public-sources.md § 3.2, which gives the full command). The script is self-
contained: readers and checks are here, it makes no request.

To run in the tools container, never from a folder of fetched files:

    python3 -I bflegacy_layer.py <clone: …/BF_Assets/content/unit> <our content/> <mst-json/> \
        <new folder of the layer> <PNG fetched by Git LFS: …/BF-Legacy-lfs/unit> \
        <content/ of the first layer (an empty folder if there is none)> <commit of the clone>

Sources: the CSV (and .sam) files of the clone, the PNG files fetched by scripts/lfs_fetch.py (the clone only has
their pointers). Each file is classified (<layer>/SORT.tsv, TRI.tsv before 2026-12-06; column batch):
  common       already in our dump or in the first layer (path, or name: the server also looks up
               by name): the first layer therefore always keeps its file;
  useful       absent from both, with a game name, of a unit of unit_mst or cited by one of our
               tables: copied into <layer>/content/;
  unused       with a game name, but of a unit absent from unit_mst and not cited by our tables;
  eu_variant   version name of the EU client (…__v2.png) whose base name is already served: the
               Global client requests the base name, and the Global file keeps its place;
  remake       name outside the game's conventions (working copy, test, number 99xxxx);
  refused      a useful file whose place is taken, or whose check fails.
EU version for lack of a Global file: when the base name exists neither in the dump, nor in the
first layer, nor in BF-Legacy, the file …__vN (the highest version) is validated as the
base name would be; if useful, it is placed in the layer UNDER THE BASE NAME. The manifest keeps
its original name (columns origin and eu_version).
Each copy is checked again: hash of the source (and of the Git LFS pointer for a PNG), PNG
decoded, unit_cgg and unit_cgs read with the rules of internal/unitanim, header of a .sam.
<layer>/MANIFEST.tsv: placed path, size, SHA-256, repository, commit, original path, channel,
check, eu_version (the original name of a file placed under its base name, "-" otherwise).
<layer>/ANIMATIONS.txt: units whose battle animation becomes composable thanks to the layer.
The files of the clone are only read and copied.
"""
import csv
import hashlib
import io
import json
import os
import re
import shutil
import struct
import sys
import zlib

if len(sys.argv) != 8:
    sys.exit(__doc__)
CLONE, OURS, MST, LAYER, LFS, COUCHE1, COMMIT = sys.argv[1:8]
REPO = "https://github.com/MastroCaleb/BF-Legacy"
ORIGIN = "Assets/BF_Assets/content/unit/"
GAME = re.compile(r"unit_(?:anime|ills_full|ills_thum|ills_battle|cgg|idle_cgs|move_cgs|atk_cgs)_([1-9]\d*)(_[UL]\d*)?\.(?:png|csv)")
VERSION = re.compile(r"(.+?)__v(\d+)(\.\w+)")
POINTER = re.compile(rb"^oid sha256:([0-9a-f]{64})\nsize (\d+)", re.M)
MAX_FRAMES, MAX_PARTS, MAX_STEPS = 4096, 1024, 1024       # internal/unitanim/unitanim.go


# ------------------------------------------------------------ check by type

def _png(d):
    if d[:8] != b"\x89PNG\r\n\x1a\n":
        return "invalid: not a PNG"
    p, idat, ihdr, end = 8, [], None, False
    while p + 12 <= len(d):
        n, name = struct.unpack(">I4s", d[p:p + 8])
        body = d[p + 8:p + 8 + n]
        if len(body) != n or p + 12 + n > len(d):
            return "invalid: truncated PNG"
        if zlib.crc32(name + body) != struct.unpack(">I", d[p + 8 + n:p + 12 + n])[0]:
            return "invalid: PNG, wrong checksum"
        if name == b"IHDR":
            ihdr = struct.unpack(">IIBBBBB", body)
        elif name == b"IDAT":
            idat.append(body)
        elif name == b"IEND":
            end = True
            break
        p += 12 + n
    if not ihdr or not end or not idat:
        return "invalid: incomplete PNG"
    width, top, depth, color, _, _, interlace = ihdr
    try:
        raw = zlib.decompress(b"".join(idat))
    except zlib.error:
        return "invalid: PNG, unreadable pixels"
    channels = {0: 1, 2: 3, 3: 1, 4: 2, 6: 4}.get(color)
    if channels is None or width == 0 or top == 0:
        return "invalid: PNG, inconsistent header"
    if not interlace and len(raw) != top * (1 + (width * channels * depth + 7) // 8):
        return "invalid: PNG, inconsistent pixel size"
    return "png %dx%d decoded" % (width, top)


def _jpeg(d):
    if d[:2] != b"\xff\xd8":
        return "invalid: not a JPEG"
    p, dims = 2, None
    while p + 4 <= len(d):
        if d[p] != 0xFF:
            return "invalid: JPEG, marker expected"
        m = d[p + 1]
        if m == 0xFF:
            p += 1
            continue
        n = struct.unpack(">H", d[p + 2:p + 4])[0]
        if 0xC0 <= m <= 0xCF and m not in (0xC4, 0xC8, 0xCC):
            top, width = struct.unpack(">HH", d[p + 5:p + 9])
            dims = (width, top)
        if m == 0xDA:
            break
        p += 2 + n
    if dims is None or b"\xff\xd9" not in d[-4096:]:
        return "invalid: incomplete JPEG"
    return "jpeg %dx%d (structure read)" % dims


def _text(d):
    try:
        return d.decode("utf-8")
    except UnicodeDecodeError:
        return None


def check(path, data=None):
    """Checks a file according to its extension. Returns a short description, "invalid: …" otherwise."""
    if data is None:
        with open(path, "rb") as f:
            data = f.read()
    d = data
    ext = os.path.splitext(path)[1].lower().lstrip(".")
    if not d:
        return "invalid: empty file"
    if ext == "png":
        return _png(d)
    if ext in ("jpg", "jpeg"):
        return _jpeg(d)
    if ext == "gif":
        if d[:6] in (b"GIF87a", b"GIF89a") and len(d) > 13:
            return "gif %dx%d (header read)" % struct.unpack("<HH", d[6:10])
        return "invalid: not a GIF"
    if ext == "webp":
        if d[:4] == b"RIFF" and d[8:12] == b"WEBP" and struct.unpack("<I", d[4:8])[0] + 8 == len(d):
            return "webp (container read)"
        return "invalid: not a WebP"
    if ext == "woff2":
        return "woff2 (header read)" if d[:4] == b"wOF2" else "invalid: not a WOFF2"
    if ext == "ico":
        return "ico (header read)" if d[:4] == b"\x00\x00\x01\x00" else "invalid: not an ICO"
    if ext in ("mp3", "ogg", "m4a"):
        ok = d[:3] == b"ID3" or d[:4] == b"OggS" or d[4:8] == b"ftyp" or (d[0] == 0xFF and d[1] & 0xE0 == 0xE0)
        return ext + " (header read)" if ok else "invalid: unrecognised audio"
    t = _text(d)
    if ext == "json":
        if t is None:
            return "invalid: JSON, not UTF-8"
        try:
            v = json.loads(t)
        except ValueError:
            return "invalid: unreadable JSON"
        return "json read (%s, %d elements)" % (type(v).__name__, len(v) if hasattr(v, "__len__") else 1)
    if ext in ("csv", "tsv"):
        t = t if t is not None else d.decode("latin-1")
        if "<html" in t[:2000].lower():
            return "invalid: HTML page instead of the file"
        try:
            lines = sum(1 for _ in csv.reader(io.StringIO(t), delimiter="\t" if ext == "tsv" else ","))
        except csv.Error:
            return "invalid: unreadable CSV"
        return "%s read (%d lines)" % (ext, lines)
    if ext in ("html", "htm"):
        if t is not None and ("<html" in t[:4000].lower() or "<!doctype" in t[:200].lower()):
            return "html read (%d bytes)" % len(d)
        return "invalid: not HTML"
    if ext in ("txt", "js", "mjs", "css", "xml", "svg", "webmanifest", "map"):
        if t is None:
            return "invalid: text, not UTF-8"
        if ext not in ("xml", "svg") and "<html" in t[:2000].lower():
            return "invalid: HTML page instead of the file"
        return "%s read (%d lines, not executed)" % (ext, t.count("\n") + 1)
    if t is not None and "<html" in t[:2000].lower():
        return "invalid: HTML page instead of the file"
    if ext == "dat":
        return "dat (encrypted MST table: decrypt with scripts/mst_decode.py)"
    return "%s not checked (binary, %d bytes)" % (ext or "no extension", len(d))


# ------------------------------------------------------------ readers (rules of internal/unitanim)

def lines(d, maximum):
    if d[:3] == b"\xef\xbb\xbf":
        d = d[3:]
    out = []
    for l in d.decode("utf-8", "replace").split("\n"):
        l = l.strip().rstrip(",")
        if not l:
            continue
        if len(out) >= maximum:
            raise ValueError("more than %d lines" % maximum)
        out.append(l.split(","))
    return out


def number(s):
    s = s.strip()
    if not re.fullmatch(r"[+-]?(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?", s):
        raise ValueError("field %r" % s)
    try:
        n = int(s, 10)
    except ValueError:
        f = float(s)                    # ValueError if unreadable
        if f != f or f < -(1 << 20) or f > (1 << 20):
            raise ValueError("field %r" % s)
        return int(round(f))
    if n < -(1 << 20) or n > (1 << 20):
        raise ValueError("value out of bounds %r" % s)
    return n


def read_cgg(d):
    """Same rejections as unitanim.ParseCGG. Returns the number of frames."""
    ranks = lines(d, MAX_FRAMES)
    for i, r in enumerate(ranks):
        v = [number(x) for x in r]
        if len(v) < 2 or v[1] < 0 or v[1] > MAX_PARTS or len(v) != 2 + 11 * v[1]:
            raise ValueError("CGG, line %d: %d fields" % (i + 1, len(v)))
        for k in range(v[1]):
            p = v[2 + 11 * k:]
            if p[8] < 0 or p[9] < 0:
                raise ValueError("CGG, line %d: part with a negative size" % (i + 1))
    if not ranks:
        raise ValueError("empty CGG")
    return len(ranks)


def read_cgs(d):
    """Same rejections as unitanim.ParseCGS. Returns the number of steps."""
    ranks = lines(d, MAX_STEPS)
    for i, r in enumerate(ranks):
        v = [number(x) for x in r]
        if len(v) != 4:
            raise ValueError("CGS, line %d: %d fields" % (i + 1, len(v)))
    if not ranks:
        raise ValueError("empty CGS")
    return len(ranks)


def verify(path, d):
    """Check of a file of the layer. Returns a description, raises ValueError otherwise."""
    name = os.path.basename(path)
    if name.startswith("unit_cgg_") and name.endswith(".csv"):
        return "unit_cgg read (%d frames)" % read_cgg(d)
    if re.fullmatch(r"unit_[a-z]+_cgs_\d+\.csv", name):
        return "unit_cgs read (%d steps)" % read_cgs(d)
    t = check(path, d)
    if t.startswith("invalid"):
        raise ValueError(t)
    if name.endswith(".png") and not t.startswith("png"):
        raise ValueError("PNG not decoded: " + t)
    return t


# ------------------------------------------------------------ our tables

def names_and_ids():
    """Units of unit_mst and file names (png, csv, jpg) that our tables cite."""
    ids, names = set(), set()
    pattern = re.compile(r"[A-Za-z0-9_]+\.(?:png|csv|jpg)")
    for f in sorted(os.listdir(MST)):
        if not f.endswith(".json"):
            continue
        with open(os.path.join(MST, f), encoding="utf-8", errors="replace") as fh:
            t = fh.read()
        names.update(m.lower() for m in pattern.findall(t))
        if f == "unit_mst.json":
            ids.update(int(x) for x in re.findall(r'"pn16CNah":\s*"(\d+)"', t))
    return ids, names


def sha(d):
    return hashlib.sha256(d).hexdigest()


def tree(root):
    """Relative paths and names of the files under root."""
    rels, names = set(), set()
    for d, _, fs in os.walk(root):
        for f in fs:
            rels.add(os.path.relpath(os.path.join(d, f), root))
            names.add(f)
    return rels, names


def cited_outside_images():
    """.sam and .cgs names cited by our tables (names_and_ids only collects png, csv, jpg)."""
    names = set()
    for f in sorted(os.listdir(MST)):
        if f.endswith(".json"):
            with open(os.path.join(MST, f), encoding="utf-8", errors="replace") as fh:
                names.update(m.lower() for m in re.findall(r"[A-Za-z0-9_]+\.(?:sam|cgs)", fh.read()))
    return names


def sources():
    """(path relative to content/, source file, original path in the repository, channel)."""
    meta = 0
    for sub in ("cgg", "cgs"):
        for d, _, fs in os.walk(os.path.join(CLONE, sub)):
            for f in sorted(fs):
                if f.endswith(".meta"):
                    meta += 1
                    continue
                rel = os.path.relpath(os.path.join(d, f), CLONE)
                yield "unit/" + rel, os.path.join(d, f), ORIGIN + rel, "git"
    for f in sorted(os.listdir(os.path.join(LFS, "img"))):
        if f.endswith(".png"):
            yield "unit/img/" + f, os.path.join(LFS, "img", f), ORIGIN + "img/" + f, "git-lfs"
    sources.meta = meta


def check_file(rel, src, route, d):
    """rel: the placed path (it tells the kind of the file); src: the source, under its original name."""
    name = os.path.basename(rel)
    if route == "git-lfs":
        with open(os.path.join(CLONE, "img", os.path.basename(src)), "rb") as f:
            m = POINTER.search(f.read(400))
        if not m or m.group(1).decode() != sha(d) or int(m.group(2)) != len(d):
            raise ValueError("does not match the Git LFS pointer of the clone")
    if name.endswith(".sam"):
        if d[:4] != b"MAS." or len(d) < 64:
            raise ValueError("not a .sam (MAS. header expected)")
        return "sam (MAS. header read, %d images cited)" % len(set(re.findall(rb"unit_anime_\w+\.png", d)))
    return verify(rel, d)


def main():
    ids, names = names_and_ids()
    names |= cited_outside_images()
    dump_rels, dump_names = tree(OURS)
    c1_rels, c1_names = tree(COUCHE1)
    bfl_names = set(os.listdir(os.path.join(CLONE, "img"))) | set(os.listdir(os.path.join(CLONE, "cgg"))) \
        | set(os.listdir(os.path.join(CLONE, "cgs")))
    print("our tables: %d units (unit_mst), %d file names cited; dump: %d files; first layer: %d"
          % (len(ids), len(names), len(dump_rels), len(c1_rels)))

    # Highest version that BF-Legacy carries for each base name (pointers included).
    highest = {}
    for n in bfl_names:
        m = VERSION.fullmatch(n)
        if m:
            b = m.group(1) + m.group(3)
            highest[b] = max(highest.get(b, 0), int(m.group(2)))

    def classer(rel, name):
        """(batch, reason, placed path). The placed path is not rel for an EU version placed under
        its base name."""
        if rel in dump_rels or name in dump_names:
            return "common", "already in our dump", rel
        if rel in c1_rels or name in c1_names:
            return "common", "already in the first layer, which keeps its file", rel
        m = VERSION.fullmatch(name)
        if m:
            base = m.group(1) + m.group(3)
            rel_base = os.path.join(os.path.dirname(rel), base)
            ou = "our dump" if rel_base in dump_rels or base in dump_names else \
                "the first layer" if rel_base in c1_rels or base in c1_names else \
                "BF-Legacy, sorted on its own" if base in bfl_names else None
            if ou:
                return "eu_variant", "version name of the EU client; the base name is served by " + ou, rel
            if int(m.group(2)) < highest.get(base, 0):
                return "eu_variant", "version name of the EU client; BF-Legacy has a higher version", rel
            batch, reason, _ = classer(rel_base, base)          # validated as the base name would be
            if batch == "useful":
                return "useful", "EU version placed under the base name %s, for lack of a Global file (%s)" % (base, reason), rel_base
            return "eu_variant", "version name of the EU client; its base name would be unused (%s)" % reason, rel
        if name.lower() in names:
            return "useful", "name cited by our tables", rel
        m = GAME.fullmatch(name)
        if not m:
            return "remake", "name outside the game's conventions", rel
        uid = int(m.group(1))
        if m.group(2):
            return "unused", "Summoner image that summoner_image_mst does not cite", rel
        if uid in ids:
            return "useful", "unit %d of unit_mst" % uid, rel
        if 990000 <= uid <= 999999:
            return "remake", "number 99xxxx, outside the game", rel
        return "unused", "unit %d absent from unit_mst" % uid, rel

    tri, manifest, rejections, placed = [], [], [], set()
    count, bytes_, common_files = {}, {}, {"identical": 0, "line_endings": 0, "different": 0, "elsewhere": 0}
    for rel, src, origin, route in sources():
        name = os.path.basename(rel)
        with open(src, "rb") as f:
            d = f.read()
        batch, reason, pose = classer(rel, name)
        if batch == "common":
            other = os.path.join(OURS if rel in dump_rels else COUCHE1, rel)
            if os.path.isfile(other):
                with open(other, "rb") as f:
                    a = f.read()
                common_files["identical" if a == d else "line_endings" if a.split() == d.split() else "different"] += 1
            else:
                common_files["elsewhere"] += 1
        if batch == "useful" and pose in placed:
            batch, reason = "refused", "another file is already placed under this name"
            rejections.append((rel, reason))
        elif batch == "useful":
            placed.add(pose)
            dst = os.path.join(LAYER, "content", pose)
            os.makedirs(os.path.dirname(dst), exist_ok=True)
            already = False                      # do not rewrite a file that a server may be reading
            if os.path.isfile(dst):
                with open(dst, "rb") as f:
                    already = f.read() == d
            if not already:
                shutil.copyfile(src, dst)
            with open(dst, "rb") as f:
                copy_ = f.read()
            try:
                if copy_ != d:
                    raise ValueError("copy differs from the source")
                manifest.append(["content/" + pose, len(d), sha(d), REPO, COMMIT, origin, route,
                                  check_file(pose, src, route, copy_), name if pose != rel else "-"])
            except ValueError as err:
                os.remove(dst)
                placed.discard(pose)
                rejections.append((rel, str(err)))
                batch, reason = "refused", "check of the layer: %s" % err
        count[batch] = count.get(batch, 0) + 1
        bytes_[batch] = bytes_.get(batch, 0) + len(d)
        tri.append([rel, batch, reason, len(d), sha(d), origin, route, "content/" + pose if batch == "useful" else "-"])

    for name, lines, header in (("MANIFEST.tsv", manifest, ["path", "size", "sha256", "repository", "commit", "origin", "channel", "check", "eu_version"]),
                                ("SORT.tsv", tri, ["path", "batch", "reason", "size", "sha256", "origin", "channel", "placed"])):
        with open(os.path.join(LAYER, name), "w", encoding="utf-8", newline="") as f:
            w = csv.writer(f, delimiter="\t", lineterminator="\n")
            w.writerow(header)
            w.writerows(sorted(lines))

    # ---- summary
    print("files sorted: %d (%d Unity .meta files ignored)" % (len(tri), sources.meta))
    for batch in sorted(count):
        print("batch %-12s %5d files %10d bytes" % (batch, count[batch], bytes_[batch]))
    print("common files compared: %(identical)d byte-identical, %(line_endings)d identical up to line endings, %(different)d different, "
          "%(elsewhere)d stored elsewhere on our side" % common_files)
    by = {}
    for l in tri:
        if l[1] != "common":
            v = by.setdefault(l[1], {}).setdefault((re.sub(r"\d+", "N", os.path.basename(l[0])), re.sub(r"\d+", "N", l[2])), [0, 0, []])
            v[0] += 1
            v[1] += l[3]
            v[2].append(os.path.basename(l[0]))
    for batch in sorted(by):
        print("--- " + batch)
        for (kind, reason), (n, o, ex) in sorted(by[batch].items(), key=lambda kv: -kv[1][0]):
            print("  %4d %9d B  %s  [%s]  %s" % (n, o, kind, reason, " ".join(ex[:4])))
    # PNG files of the clone left as pointers and absent everywhere: the sort would be missing them
    missing = [f for f in sorted(os.listdir(os.path.join(CLONE, "img"))) if f.endswith(".png")
                 and f not in dump_names and f not in c1_names and not os.path.isfile(os.path.join(LFS, "img", f))]
    sort = {}
    for f in missing:
        sort.setdefault(classer("unit/img/" + f, f)[0], []).append(f)
    print("PNG files of the clone neither on our side nor fetched by Git LFS: %d; what the sort would do with them: %s"
          % (len(missing), ", ".join("%s %d" % (k, len(v)) for k, v in sorted(sort.items()))))
    print("  to fetch with Git LFS (useful): %s" % " ".join(sort.get("useful", [])))
    # images cited by the .sam files of the layer
    for l in manifest:
        if l[0].endswith(".sam"):
            with open(os.path.join(LAYER, l[0]), "rb") as f:
                cit = sorted(set(m.decode() for m in re.findall(rb"unit_anime_\w+\.png", f.read())))
            abs_ = [c for c in cit if c not in dump_names and c not in c1_names]
            print("%s: %d images cited, %d absent on our side (Git LFS pointers of the clone: %d)"
                  % (os.path.basename(l[0]), len(cit), len(abs_), sum(1 for c in abs_ if c in bfl_names)))
    for rel, err in rejections[:20]:
        print("REJECTED  %s: %s" % (rel, err))
    print("layer: %d files, %d bytes, %d rejected" % (len(manifest), sum(l[1] for l in manifest), len(rejections)))
    eu = [l for l in manifest if l[8] != "-"]
    print("of which EU versions placed under the base name, for lack of a Global file: %d (%d bytes)" % (len(eu), sum(l[1] for l in eu)))
    for l in eu:
        print("  %s  <-  %s  [%s]" % (l[0], l[8], l[7]))
    extra = sorted(tree(os.path.join(LAYER, "content"))[0] - set(l[0][len("content/"):] for l in manifest))
    if extra:
        print("WARNING: %d files of the layer outside the manifest: %s" % (len(extra), " ".join(extra[:10])))

    # ---- composable battle animation: sprite sheet + unit_cgg + idle sequence, by roots
    c2_rels = set(l[0][len("content/"):] for l in manifest)
    units = set()
    for rels in (dump_rels, c1_rels, c2_rels):
        for r in rels:
            m = re.fullmatch(r"unit/cgg/unit_cgg_(\d+)\.csv", r)
            if m:
                units.add(int(m.group(1)))

    # Safeguard: a 4 x 4 sprite sheet (a filler image, which a first layer may
    # carry) decodes and composes, but shows nothing. It is counted separately.
    roots = {"c1": (c1_rels, COUCHE1), "c2": (c2_rels, os.path.join(LAYER, "content")), "dump": (dump_rels, OURS)}
    view = {}

    def true_one(root, rel):
        if (root, rel) not in view:
            with open(os.path.join(root, rel), "rb") as f:
                e = f.read(24)
            view[(root, rel)] = len(e) == 24 and (int.from_bytes(e[16:20], "big") > 4 or int.from_bytes(e[20:24], "big") > 4)
        return view[(root, rel)]

    def composables(*order):
        def first(rel):
            for k in order:
                if rel in roots[k][0]:
                    return roots[k][1]
        all_, true_ones = set(), set()
        for u in units:
            pl = first("unit/img/unit_anime_%d.png" % u)
            if pl and first("unit/cgg/unit_cgg_%d.csv" % u) and first("unit/cgs/unit_idle_cgs_%d.csv" % u):
                all_.add(u)
                if true_one(pl, "unit/img/unit_anime_%d.png" % u):
                    true_ones.add(u)
        return all_, true_ones
    (alone, v_alone), (with1, v_with1), (with2, v_with2) = composables("dump"), composables("c1", "dump"), composables("c1", "c2", "dump")
    won, empty = sorted(v_with2 - v_with1), sorted((with2 - with1) - v_with2)
    print("files present (sprite sheet, unit_cgg, idle): dump alone %d; with the first layer %d (+%d); with both %d (+%d)"
          % (len(alone), len(with1), len(with1 - alone), len(with2), len(with2 - with1)))
    print("composable animation, real sprite sheet (more than 4 x 4): dump alone %d; with the first layer %d (+%d); "
          "with both %d (+%d)" % (len(v_alone), len(v_with1), len(v_with1 - v_alone), len(v_with2), len(won)))
    print("of which units of unit_mst: %d, %d, %d" % (len(v_alone & ids), len(v_with1 & ids), len(v_with2 & ids)))
    print("4 x 4 sprite sheet, nothing to see: %d with the first layer, %d more with the second: %s"
          % (len(with1 - v_with1), len(empty), " ".join(str(u) for u in empty)))
    for u in won:
        print("  %d: %s" % (u, ", ".join("%s from %s" % (g, "the layer" if r in c2_rels else "the first layer" if r in c1_rels else "our dump")
                                         for g, r in (("sprite sheet", "unit/img/unit_anime_%d.png" % u), ("unit_cgg", "unit/cgg/unit_cgg_%d.csv" % u),
                                                      ("idle", "unit/cgs/unit_idle_cgs_%d.csv" % u)))))
    with open(os.path.join(LAYER, "ANIMATIONS.txt"), "w", encoding="utf-8") as f:
        f.write("".join("%d\n" % u for u in won))
    return 0


if __name__ == "__main__":
    sys.exit(main())
