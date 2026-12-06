#!/usr/bin/env python3
"""Enemy AI table of May 2017 -> archive override server/archive/ai.json.

The table (cheahjs/bravefrontier_data, ai.json: the client table XkBhe70R decoded by bfdb) is
converted to the archive format (AiRecord). Only AIs **missing** from the archive that can be
written as is go into the override; nothing the archive already has is replaced:

  <out>/server/archive/ai.json        the override (with --with: the AIs of a battle batch first);
  <out>/batch-1-ai-with-2017.json     the same, in an admin import envelope;
  <out>/AI-2017.tsv                   one line per AI of the table: added, already present (identical
                                      or different), set aside, refused, and who cites it;
  <out>/ai-2017-different.json        the AIs present on both sides and different, side by side;
  <out>/ai-2017-set-aside.json        the AIs that cannot be written as is (not served).
Outputs written before 2026-12-06 carry the old French names (lot-1-ia-avec-2017.json, IA-2017.tsv,
ia-2017-differentes.json, ia-2017-de-cote.json).

    python3 -I ai_2017.py --table /data/sources/bravefrontier_data/ai.json \\
        --archive /data/sources/bf-private-server-data/archive --mst /data/game/mst-json \\
        --dumps /data/sources/bravefrontier_data --gists /data/sources/gists \\
        --with <batch>/server/archive/ai.json --out <new directory>
"""
import argparse
import collections
import glob
import json
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))  # -I removes the script's directory
from fights_origin import Rejection, convert_ai, write_json, monsters_of, sha256, table  # noqa: E402


def main():
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    ap.add_argument("--table", required=True)
    ap.add_argument("--archive", required=True)
    ap.add_argument("--mst", required=True)
    ap.add_argument("--dumps", required=True)
    ap.add_argument("--gists", required=True)
    ap.add_argument("--with", dest="with_", default="", help="ai.json override of a battle batch, kept first")
    ap.add_argument("--out", required=True)
    ap.add_argument("--commit", default="")
    ap.add_argument("--x11", action="store_true",
                    help="format of extension X11: multi-parameter conditions as is, 72 actions at most")
    a = ap.parse_args()
    if os.path.exists(a.out) and os.listdir(a.out):
        sys.exit("the output directory exists and is not empty: choose a new one")
    source = json.load(open(a.table, encoding="utf-8"))
    archive = {r["id"]: r for r in json.load(open(os.path.join(a.archive, "ai.json"), encoding="utf-8"))}
    missions = json.load(open(os.path.join(a.archive, "mission.json"), encoding="utf-8"))

    # Who cites these ids?
    cite_archive = collections.Counter(m["ai_id"] for r in missions for m in monsters_of(r))
    cites_units = collections.Counter(int(r["i74vGUFa"]) for r in table(a.mst, "unit_mst.json")
                                      if str(r.get("i74vGUFa", "")).isdigit())
    cites_captures = collections.Counter()
    files = sorted(glob.glob(os.path.join(glob.escape(a.dumps), "missions_parsed", "*.json"))) + \
        sorted(f for f in glob.glob(os.path.join(glob.escape(a.gists), "*", "*")) if os.path.isfile(f))
    for f in files:
        try:
            doc = json.load(open(f, encoding="utf-8"))
            body = next(iter(doc.values()))
            waves = body.get("battles") or [{"monsters": body.get("monsters") or []}]
        except (ValueError, AttributeError, StopIteration, TypeError):
            continue
        seen = set()
        for v in waves:
            for m in (v.get("monsters") or []) + (v.get("unused battle monsters") or []):
                if str(m.get("ai id", "")).isdigit():
                    seen.add(int(m["ai id"]))
        for k in (body.get("included ai") or {}) if isinstance(body.get("included ai"), dict) else ():
            if str(k).isdigit():
                seen.add(int(k))
        for i in seen:
            cites_captures[i] += 1

    added, different, set_aside, lines = [], [], [], []
    for key in sorted(source, key=lambda k: int(k) if k.isdigit() else 0):
        if not key.isdigit() or int(key) == 0:
            lines.append((key, "", 0, "refused", "non-numeric id"))
            continue
        i, ia = int(key), source[key]
        name = str(ia.get("name", ""))
        try:
            actions, rewritten = convert_ai(ia, [], [], texts=a.x11, max_actions=72 if a.x11 else None)
        except (Rejection, KeyError, ValueError, TypeError) as e:
            lines.append((i, name, len(ia.get("actions") or []), "refused", str(e)))
            continue
        rec = {"id": i, "name": name, "actions": actions}
        if i in archive:
            if archive[i]["actions"] == actions:
                lines.append((i, name, len(actions), "present_identical", ""))
            else:
                different.append({"id": i, "archive": archive[i], "table_2017": rec})
                lines.append((i, name, len(actions), "present_different",
                               "the archive is kept (%s, %d actions)" % (archive[i]["name"], len(archive[i]["actions"]))))
        elif rewritten:
            set_aside.append(rec)
            lines.append((i, name, len(actions), "set_aside",
                           "%d multi-parameter condition(s), which the archive format does not carry" % rewritten))
        else:
            added.append(rec)
            lines.append((i, name, len(actions), "added", ""))

    head = json.load(open(a.with_, encoding="utf-8"))["records"] if a.with_ else []
    taken = {r["id"] for r in head}
    file = {"format": 1, "file": "ai.json", "records": head + [r for r in added if r["id"] not in taken]}
    b = write_json(os.path.join(a.out, "server", "archive", "ai.json"), file)
    write_json(os.path.join(a.out, "batch-1-ai-with-2017.json"), {
        "format": "bf-web-export", "version": 1, "exported_at": "2026-11-12T00:00:00Z", "server_commit": a.commit,
        "domain": "missions", "files": {"server/archive/ai.json": file}, "records": {}})
    write_json(os.path.join(a.out, "ai-2017-different.json"), different)
    write_json(os.path.join(a.out, "ai-2017-set-aside.json"), set_aside)
    with open(os.path.join(a.out, "AI-2017.tsv"), "w", encoding="utf-8") as f:
        f.write("ai\tname\tactions\tstate\tnote\tarchive_monsters\tunits_unit_mst\tcaptures\n")
        for i, name, n, state, rem in lines:
            k = i if isinstance(i, int) else -1
            f.write("%s\t%s\t%d\t%s\t%s\t%d\t%d\t%d\n" % (i, name, n, state, rem, cite_archive.get(k, 0),
                                                       cites_units.get(k, 0), cites_captures.get(k, 0)))
    states = collections.Counter(x[3] for x in lines)
    ids = {r["id"] for r in added}
    print("table: %d AIs; %s" % (len(source), "; ".join("%s: %d" % kv for kv in sorted(states.items()))))
    print("override: %d records (%d from a battle batch, %d from the table), %d bytes, sha256 %s" % (
        len(file["records"]), len(head), len(file["records"]) - len(head), len(b), sha256(b)))
    print("added AIs cited: by an archive monster %d; by a unit of unit_mst %d; by a capture %d" % (
        sum(1 for i in ids if cite_archive.get(i)), sum(1 for i in ids if cites_units.get(i)),
        sum(1 for i in ids if cites_captures.get(i))))
    all_ = {int(k) for k in source if k.isdigit()}
    missing_units = sorted(i for i in cites_units if i and i not in archive)
    print("AI ids of unit_mst missing from the archive: %d, of which %d in the 2017 table" % (
        len(missing_units), sum(1 for i in missing_units if i in all_)))
    print("AI ids of the archive monsters missing from the archive: %d" % (
        sum(1 for i in cite_archive if i not in archive)))
    if different:
        d = different[0]
        print("example of a difference: AI %d \"%s\": %d actions in the archive, %d in the table" % (
            d["id"], d["table_2017"]["name"], len(d["archive"]["actions"]), len(d["table_2017"]["actions"])))


if __name__ == "__main__":
    main()
