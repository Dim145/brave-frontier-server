#!/usr/bin/env python3
"""Prints the Vortex as the server builds it: categories, areas and dungeons, in the client's
order, with the areas the server keeps from the client and why.

The client's order (emulator, 2026-12-12): the root sorted by XuJL4pc5, largest first, with
Parade Garden drawn last (the server sends it at 99999); a sub-level in the order of the area
table, which is by id, then the rows an overlay adds, in the overlay's order. XuJL4pc5 counts
for nothing below the root, so the server sorts the rows of a sub-level by XuJL4pc5 before
sending the table (E54, BF_VORTEX_ORDER; --table-order shows the table order instead).
Dungeons: largest XuJL4pc5 first. With BF_VORTEX_COUNTDOWN on,
the server also moves to the top of the root, while it is open, an area whose open dungeons
all close (E52); the script reads no rules.json and shows the areas where the table puts them.

It repeats the curation of internal/cache (setup_tables.go, loadGeography): a Vortex area is
an area of land 99 below 200000, or nested under one (not the area of a trial, Trial of the
Gods); an area is hidden when it is empty, when
its name or one of its dungeons' names is not displayable, or when it repeats the banners of
an area kept before it (smallest display order first); a category is never hidden.

The client lists either the sub-areas of an area or its dungeons, never both: an area that
shows a sub-area puts its own dungeons out of reach. They are marked "[out of reach: the
client lists the sub-areas]" and counted at the end.

    python3 scripts/vortex_tree.py [--overlay server/mst/area_mst.json] [--mst data/game/mst-json]

--overlay: area_mst rows of an overlay (rows mode), put in place of the table's rows with the
same id, as the server does at startup. The day of a dungeon is the one of its banner
(sp_quest_banner_<day>); server/vortex.json and BF_VORTEX_ALWAYS_OPEN_DUNGEONS are not read.
"""
import argparse
import collections
import json
import sys

VORTEX_LAND = 99
VORTEX_AREA_MAX = 200000
ALWAYS_OPEN = {100000, 100050, 100100, 100300}  # BF_VORTEX_ALWAYS_OPEN_DUNGEONS default
PARADE_GARDEN, PARADE_ORDER = 100600, 99999  # the order the server sends for Parade Garden
TRIAL_DUNGEONS = {800051, 2000000, 2100000}  # kTrialDungeonIDs: their areas are left to the trials
DAYS = ['monday', 'tuesday', 'wednesday', 'thursday', 'friday', 'saturday', 'sunday', 'weekend']


def table(path):
    with open(path, encoding='utf-8') as f:
        d = json.load(f)
    return d[next(iter(d))]


def parent_of(area):
    p = area.get('sHMai2ZG')
    return int(p) if p not in (None, '', '0') else 0


def displayable(name):
    # internal/cache isDisplayableName: ASCII only, never three "?" in a row (a name decoded
    # with the wrong code page).
    return all(ord(c) <= 0x7F for c in name or '') and '???' not in (name or '')


def banner_day(banner):
    banner = banner or ''
    if not banner.startswith('sp_quest_banner_'):
        return ''
    rest = banner[len('sp_quest_banner_'):]
    return next((d[:3] for d in DAYS if rest.startswith(d)), '')


def main():
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument('--mst', default='data/game/mst-json', help='folder of the MST tables (JSON)')
    ap.add_argument('--overlay', help='area_mst.json of an overlay, rows mode')
    ap.add_argument('--table-order', action='store_true',
                    help='list a sub-level in table order, as with BF_VORTEX_ORDER=false (E54)')
    args = ap.parse_args()

    # Rows in the order the server sends them: the table's, a replaced row in its place, the
    # added rows after them in the overlay's order (internal/forge/mst_overlay.go).
    overlay_rows = []
    if args.overlay:
        with open(args.overlay, encoding='utf-8') as f:
            overlay_rows = json.load(f)['rows']
    replaced = {int(r['VjCY7rX4']): r for r in overlay_rows}
    areas, position = {}, {}
    for row in table(f'{args.mst}/area_mst.json'):
        i = int(row['VjCY7rX4'])
        if i not in areas:
            areas[i] = replaced.get(i, row)
            position[i] = len(position)
    for row in overlay_rows:
        i = int(row['VjCY7rX4'])
        if i not in areas:
            areas[i] = row
            position[i] = len(position)
    if PARADE_GARDEN in areas:
        areas[PARADE_GARDEN] = dict(areas[PARADE_GARDEN], XuJL4pc5=str(PARADE_ORDER))
    missions = table(f'{args.mst}/mission_mst.json')
    keyed = {int(k['MHx05sXt']) for k in table(f'{args.mst}/dungeon_key_mst.json')}

    dungeons = table(f'{args.mst}/dungeon_mst.json')
    trial_areas = {int(d['VjCY7rX4']) for d in dungeons if int(d['MHx05sXt']) in TRIAL_DUNGEONS}
    nested = set()
    for i, a in areas.items():
        if int(a['9C64Qwe0']) != VORTEX_LAND or i < VORTEX_AREA_MAX or i in trial_areas:
            continue
        at = a
        for _ in range(8):
            p = areas.get(parent_of(at))
            if not p or int(p['9C64Qwe0']) != VORTEX_LAND:
                break
            at = p
            if 0 < int(at['VjCY7rX4']) < VORTEX_AREA_MAX:
                nested.add(i)
                break

    def is_vortex(i):
        return i < VORTEX_AREA_MAX or i in nested

    missions_of = collections.defaultdict(list)
    for m in missions:
        missions_of[int(m['MHx05sXt'])].append(int(m['j28VNcUW']))
    in_area = collections.defaultdict(list)
    for d in dungeons:
        if int(d['9C64Qwe0']) == VORTEX_LAND and is_vortex(int(d['VjCY7rX4'])):
            in_area[int(d['VjCY7rX4'])].append(d)
    parents = {parent_of(a) for a in areas.values() if parent_of(a)}
    vortex = sorted((a for i, a in areas.items() if int(a['9C64Qwe0']) == VORTEX_LAND and is_vortex(i)),
                    key=lambda a: (int(a['XuJL4pc5']), int(a['VjCY7rX4'])))

    hidden, seen = {}, {}
    for a in vortex:
        i = int(a['VjCY7rX4'])
        if i in parents:
            continue
        ds = in_area.get(i)
        if not ds:
            hidden[i] = 'empty'
        elif not displayable(a['V84mzqoX']) or not all(displayable(d['bWsLFP96']) for d in ds):
            hidden[i] = 'untranslated'
        else:
            key = ','.join(sorted(d['21VKZo0E'] for d in ds))
            if key in seen:
                hidden[i] = f'repeats {seen[key]}'
            else:
                seen[key] = i

    children = collections.defaultdict(list)
    for a in vortex:
        children[parent_of(a)].append(a)

    def client_order(rows, key):
        return sorted(rows, key=lambda r: (-int(r['XuJL4pc5']), int(r[key])))

    def table_order(rows):
        return sorted(rows, key=lambda r: position[int(r['VjCY7rX4'])])

    unreachable = []

    def show(a, depth):
        i = int(a['VjCY7rX4'])
        tag = f' [hidden: {hidden[i]}]' if i in hidden else ''
        print('  ' * depth + f"area {i} «{a['V84mzqoX']}» order {a['XuJL4pc5']} plate {a['H0UB8pqm']}{tag}")
        if i in hidden:
            return
        lists_areas = any(int(c['VjCY7rX4']) not in hidden for c in children.get(i, []))
        for d in client_order(in_area.get(i, []), 'MHx05sXt'):
            di = int(d['MHx05sXt'])
            state = 'key' if di in keyed else 'always' if di in ALWAYS_OPEN else banner_day(d['21VKZo0E']) or 'open'
            reach = ''
            if lists_areas:
                reach = ' [out of reach: the client lists the sub-areas]'
                unreachable.append(di)
            print('  ' * (depth + 1) + f"dungeon {di} «{d['bWsLFP96']}» [{state}] {len(missions_of.get(di, []))} mission(s){reach}")
        for c in (table_order(children.get(i, [])) if args.table_order
                  else client_order(children.get(i, []), 'VjCY7rX4')):
            show(c, depth + 1)

    root = client_order(children.get(0, []), 'VjCY7rX4')
    root.sort(key=lambda a: int(a['VjCY7rX4']) == PARADE_GARDEN)  # the client draws it last
    for a in root:
        show(a, 0)
    counts = collections.Counter(v.split(' ')[0] for v in hidden.values())
    shown = sum(1 for a in vortex if int(a['VjCY7rX4']) not in hidden)
    print(f'# {shown} area(s) shown, hidden: {dict(counts)}, '
          f'{len(unreachable)} dungeon(s) out of reach', file=sys.stderr)


if __name__ == '__main__':
    main()
