#!/usr/bin/env python3
"""Fetches named Git LFS objects without git-lfs (GitHub's "batch" API, standard library).

A partial clone without git-lfs holds only pointers ("oid sha256:…", "size …"). This script
reads those pointers, asks for the download URLs in batches, fetches each object one after
the other and checks its size and SHA-256 hash against the pointer. The files go into a separate
directory (the clone is not touched), with a MANIFEST.tsv (MANIFESTE.tsv in a directory begun
before 2026-12-06: appended to, not renamed). Nothing is executed.

    python3 -I lfs_fetch.py --repo https://github.com/MastroCaleb/BF-Legacy.git \\
        --pointers /data/sources/BF-Legacy/Assets/BF_Assets/content/unit/img \\
        --names /data/sources/BF-Legacy-lfs/a-prendre.txt --out /data/sources/BF-Legacy-lfs/unit/img

The volume weighs on the repository owner's LFS quota: name only what is missing (--max-bytes).
"""
import argparse
import hashlib
import json
import os
import re
import sys
import time
import urllib.request

NAME = re.compile(r"^[A-Za-z0-9_.() -]+$")
POINTER = re.compile(rb"^oid sha256:([0-9a-f]{64})\nsize (\d+)", re.M)


def main():
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    ap.add_argument("--repo", required=True, help="https URL of the repository (….git)")
    ap.add_argument("--pointers", required=True, help="directory of the clone's pointers")
    ap.add_argument("--names", required=True, help="one file name per line")
    ap.add_argument("--out", required=True)
    ap.add_argument("--delay", type=float, default=0.3, help="seconds between two downloads")
    ap.add_argument("--max-bytes", type=int, default=200 * 1024 ** 2)
    ap.add_argument("--max-duration", type=float, default=1500)
    a = ap.parse_args()
    if not a.repo.startswith("https://github.com/"):
        sys.exit("repository outside github.com: rejected")
    start = time.time()
    os.makedirs(a.out, exist_ok=True)
    items, total = [], 0
    for name in open(a.names, encoding="utf-8").read().split("\n"):
        name = name.strip()
        if not name or not NAME.match(name) or name.startswith("."):
            continue
        try:
            m = POINTER.search(open(os.path.join(a.pointers, name), "rb").read(400))
        except OSError:
            m = None
        if not m:
            print("no pointer: %s" % name)
            continue
        oid, size = m.group(1).decode(), int(m.group(2))
        dest = os.path.join(a.out, name)
        if os.path.exists(dest) and os.path.getsize(dest) == size:
            continue
        items.append((name, oid, size))
        total += size
    if total > a.max_bytes:
        sys.exit("%d bytes requested, cap %d: shorten the list" % (total, a.max_bytes))
    print("%d objects to fetch, %d bytes" % (len(items), total))
    taken = bytes_ = errors = 0
    # A directory begun before 2026-12-06 keeps its MANIFESTE.tsv (appended to); a new one gets
    # MANIFEST.tsv.
    man = "MANIFESTE.tsv" if os.path.exists(os.path.join(a.out, "MANIFESTE.tsv")) else "MANIFEST.tsv"
    with open(os.path.join(a.out, man), "a", encoding="utf-8") as manifest:
        for i in range(0, len(items), 50):
            batch = items[i:i + 50]
            body = json.dumps({"operation": "download", "transfers": ["basic"],
                                "objects": [{"oid": o, "size": t} for _, o, t in batch]}).encode()
            req = urllib.request.Request(a.repo + "/info/lfs/objects/batch", data=body, headers={
                "Accept": "application/vnd.git-lfs+json", "Content-Type": "application/vnd.git-lfs+json",
                "User-Agent": "git-lfs/3.4 (lecture)"})
            try:
                rep = json.load(urllib.request.urlopen(req, timeout=60))
            except Exception as e:  # noqa: BLE001: stop cleanly, the manifest says where
                print("batch rejected: %s" % e)
                errors += len(batch)
                break
            addresses = {o["oid"]: o.get("actions", {}).get("download") for o in rep.get("objects", [])}
            for name, oid, size in batch:
                if time.time() - start > a.max_duration:
                    print("maximum duration reached")
                    break
                act = addresses.get(oid)
                if not act or not str(act.get("href", "")).startswith("https://"):
                    print("object missing from the LFS server: %s" % name)
                    errors += 1
                    continue
                try:
                    r = urllib.request.urlopen(urllib.request.Request(act["href"], headers=act.get("header") or {}),
                                               timeout=120)
                    data = r.read(size + 1)
                except Exception as e:  # noqa: BLE001
                    print("failed %s: %s" % (name, e))
                    errors += 1
                    continue
                if len(data) != size or hashlib.sha256(data).hexdigest() != oid:
                    print("wrong hash or size: %s" % name)
                    errors += 1
                    continue
                dest = os.path.join(a.out, name)
                with open(dest + ".part", "wb") as f:
                    f.write(data)
                os.replace(dest + ".part", dest)
                manifest.write("%s\t%d\t%s\t%s\n" % (name, size, oid, time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())))
                manifest.flush()
                taken += 1
                bytes_ += size
                time.sleep(a.delay)
    print("fetched: %d objects, %d bytes; errors: %d; %d s" % (taken, bytes_, errors, time.time() - start))
    return 1 if errors else 0


if __name__ == "__main__":
    sys.exit(main())
