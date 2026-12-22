"""Accessibility audit of the three areas (batch W14, docs/web/accessibility.md), Playwright in a container.

Run by scripts/web-e2e.sh (BF_E2E_SCRIPT=docker/e2e/w14_a11y.py) in the pinned Playwright image,
on the Docker network of a fresh stack ("admin" account never logged in, in-game pages and
public site on). A local TCP relay shows the admin to the browser as an SSH tunnel would
(127.0.0.1:9091), as docker/e2e/run.py does.

Goal: WCAG 2.2 AA. Each page is found by following the links (one example per address
shape), then put through:
  - axe-core (rules wcag2a, wcag2aa, wcag21aa, wcag22aa; "best-practice" recorded apart);
  - the structure: language, title, a single h1, heading levels without a jump, a single
    <main>, skip link, images without alt, fields without a name, errors not tied to their
    field, tables without headers, scrolling regions without a name or keyboard access;
  - the keyboard: the Tab key followed to the end (skip link first, visible focus, focus not
    hidden, no trap);
  - the width of 320 px and the 200 % zoom (640 px for a 1280 page): neither horizontal
    scrolling nor content cut outside a scrolling region;
  - reduced motion: no lasting animation or transition.
Also: the mobile menu and the confirmation dialog (focus on opening, Escape, focus back),
the form errors (login, password, Frontier Hunter event) and the live regions of the
messages; the in-game pages at 320 × 464, then with a 200 % text.

Variables: BF_E2E_HOST, BF_E2E_ADMIN_PASSWORD, BF_E2E_NEW_PASSWORD, BF_E2E_PREFIX (w14-a11y-),
BF_E2E_OUT (/out), BF_E2E_ONLY (admin, public or game: a single area; the bounties page,
/bounty, is audited only if the admin area runs: it is the one that enables it), BF_E2E_MAX
(pages per area, default 220). The full report is <prefix>report.json. Exit code 0 if no
axe violation (of any level) and no "error" finding remains.
"""
import json
import os
import re
import socket
import sys
import threading
from urllib.parse import urlsplit, parse_qsl

from playwright.sync_api import sync_playwright

HOST = os.environ.get("BF_E2E_HOST", "bfserver")
GAME = f"http://{HOST}:8080"
ADMIN = "http://127.0.0.1:9091"
INITIAL = os.environ.get("BF_E2E_ADMIN_PASSWORD", "")
NEW_PASSWORD = os.environ.get("BF_E2E_NEW_PASSWORD", "Browser test of the W14 audit grimoire")
PREFIX = os.environ.get("BF_E2E_PREFIX", "w14-a11y-")
OUT = os.environ.get("BF_E2E_OUT", "/out")
ONLY = os.environ.get("BF_E2E_ONLY", "")
MAX_PAGES = int(os.environ.get("BF_E2E_MAX", "220") or "220")
AXE = "/vendor/axe.min.js"
FRIEND = "271828182"

failures = []
report = {"areas": {}, "interactions": [], "failures": failures, "notes": []}


def relay(local_port, target_host, target_port):
    """TCP relay 127.0.0.1:local_port -> target (the test's "SSH tunnel")."""
    srv = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    srv.bind(("127.0.0.1", local_port))
    srv.listen(16)

    def pipe(a, b):
        try:
            while True:
                data = a.recv(65536)
                if not data:
                    break
                b.sendall(data)
        except OSError:
            pass
        finally:
            for s in (a, b):
                try:
                    s.shutdown(socket.SHUT_RDWR)
                except OSError:
                    pass

    def serve():
        while True:
            client, _ = srv.accept()
            upstream = socket.create_connection((target_host, target_port))
            threading.Thread(target=pipe, args=(client, upstream), daemon=True).start()
            threading.Thread(target=pipe, args=(upstream, client), daemon=True).start()

    threading.Thread(target=serve, daemon=True).start()


def check(cond, message):
    if not cond:
        failures.append(message)
        print("FAIL:", message, flush=True)
    return cond


def note(text):
    report["notes"].append(text)
    print("note:", text, flush=True)


def shot(page, name, full=True):
    path = os.path.join(OUT, f"{PREFIX}{name}.png")
    page.screenshot(path=path, full_page=full)
    print("capture", os.path.basename(path), flush=True)


# ---- Measures in the page ------------------------------------------------------------------

AXE_JS = """async () => {
    const run = async (tags) => (await axe.run(document, {runOnly: {type: 'tag', values: tags}})).violations.map(v => ({
        id: v.id, impact: v.impact, help: v.help, nodes: v.nodes.length,
        targets: v.nodes.slice(0, 4).map(n => n.target.join(' ')),
        details: v.nodes.slice(0, 2).map(n => (n.failureSummary || '').replace(/\\s+/g, ' ').slice(0, 260))}));
    const wcag = await run(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa']);
    // A sticky save bar can cut a control at the position where the page happens to be: axe then
    // measures the part left. Each target named too small is measured again at the middle of the
    // window; what is still too small there stays a violation.
    const small = wcag.find(v => v.id === 'target-size');
    if (small && small.nodes <= small.targets.length) {
        const still = [];
        for (const target of small.targets) {
            const el = document.querySelector(target);
            el?.scrollIntoView({block: 'center', behavior: 'instant'});
            const again = el ? await axe.run(el, {runOnly: {type: 'rule', values: ['target-size']}}) : null;
            if (!again || again.violations.length) still.push(target);
        }
        window.scrollTo({top: 0, behavior: 'instant'});
        small.targets = still;
        small.nodes = still.length;
    }
    return {wcag: wcag.filter(v => v.nodes > 0), practice: await run(['best-practice'])};
}"""

# Structure: what axe does not say, or says less precisely. Each finding: [level, criterion,
# text]; level "error" (to fix) or "advice" (to look at).
STRUCTURE_JS = """(space) => {
    const out = [];
    const add = (level, sc, text) => out.push([level, sc, text]);
    const visible = (el) => {
        const r = el.getBoundingClientRect(), s = getComputedStyle(el);
        return r.width > 0 && r.height > 0 && s.visibility !== 'hidden' && s.display !== 'none';
    };
    const describe = (el) => {
        let d = el.tagName.toLowerCase();
        if (el.id) d += '#' + el.id;
        else if (el.getAttribute('name')) d += '[name=' + el.getAttribute('name') + ']';
        else if (el.classList.length) d += '.' + [...el.classList].slice(0, 2).join('.');
        return d;
    };
    if (!document.documentElement.lang) add('error', '3.1.1', 'no language on <html>');
    if (!document.title.trim()) add('error', '2.4.2', 'empty page title');
    const h1 = [...document.querySelectorAll('h1')].filter(visible);
    if (h1.length !== 1) add('error', '1.3.1', h1.length + ' visible h1 heading(s)');
    let last = 0;
    for (const h of [...document.querySelectorAll('h1,h2,h3,h4,h5,h6')].filter(visible)) {
        const level = Number(h.tagName[1]);
        if (last && level > last + 1) add('error', '1.3.1', 'level jump h' + last + ' → h' + level + ': "' + h.textContent.trim().slice(0, 50) + '"');
        last = level;
    }
    const mains = document.querySelectorAll('main').length;
    if (mains !== 1) add('error', '1.3.1', mains + ' <main> element(s)');
    if (space !== 'game') {
        const skip = document.querySelector('a.skip-link');
        if (!skip) add('error', '2.4.1', 'no skip link');
        else if (!document.getElementById((skip.getAttribute('href') || '').slice(1))) add('error', '2.4.1', 'the skip link leads nowhere');
    }
    for (const img of document.querySelectorAll('img')) {
        if (!img.hasAttribute('alt')) add('error', '1.1.1', 'image without alt: ' + (img.getAttribute('src') || '').slice(0, 60));
    }
    const named = (el) => {
        if (el.getAttribute('aria-label') || el.getAttribute('title')) return true;
        const by = el.getAttribute('aria-labelledby');
        if (by && by.split(/\\s+/).some(id => (document.getElementById(id) || {textContent: ''}).textContent.trim())) return true;
        if (el.id && [...document.querySelectorAll('label[for]')].some(l => l.htmlFor === el.id && l.textContent.trim())) return true;
        const wrap = el.closest('label');
        return !!(wrap && wrap.textContent.trim());
    };
    for (const el of document.querySelectorAll('input, select, textarea')) {
        const type = (el.getAttribute('type') || '').toLowerCase();
        if (type === 'hidden' || type === 'submit' || type === 'button' || type === 'image' || type === 'reset') continue;
        if (el.closest('[hidden]') || getComputedStyle(el).display === 'none') continue;
        if (!named(el)) add('error', '3.3.2', 'field without a name: ' + describe(el));
        if (el.getAttribute('aria-invalid') === 'true') {
            const ids = (el.getAttribute('aria-describedby') || '').split(/\\s+/).filter(Boolean);
            const texts = ids.map(id => document.getElementById(id)).filter(Boolean).map(n => n.textContent.trim()).filter(Boolean);
            if (!texts.length) add('error', '3.3.1', 'field in error without a tied message (aria-describedby): ' + describe(el));
        }
        for (const id of (el.getAttribute('aria-describedby') || '').split(/\\s+/).filter(Boolean)) {
            if (!document.getElementById(id)) add('error', '1.3.1', 'aria-describedby to a missing id (' + id + '): ' + describe(el));
        }
    }
    for (const group of document.querySelectorAll('fieldset')) {
        if (!group.querySelector('legend') && !group.getAttribute('aria-label') && !group.getAttribute('aria-labelledby'))
            add('error', '1.3.1', 'fieldset without a legend: ' + describe(group));
    }
    for (const table of document.querySelectorAll('table')) {
        if (table.getAttribute('role') === 'presentation' || !visible(table)) continue;
        if (!table.querySelector('th')) add('error', '1.3.1', 'table without a header cell: ' + describe(table));
        for (const th of table.querySelectorAll('thead th')) {
            if (!th.hasAttribute('scope')) { add('advice', '1.3.1', 'column header without scope: ' + describe(table)); break; }
        }
    }
    for (const el of document.querySelectorAll('*')) {
        const s = getComputedStyle(el);
        if (!/(auto|scroll)/.test(s.overflowX + s.overflowY) || !visible(el) || el === document.documentElement || el === document.body) continue;
        if (el.scrollWidth <= el.clientWidth + 1 && el.scrollHeight <= el.clientHeight + 1) continue;
        if (el.tagName === 'TEXTAREA' || el.tagName === 'SELECT' || el.tagName === 'DIALOG' || el.closest('dialog')) continue;
        const focusable = el.tabIndex >= 0 || el.querySelector('a[href], button, input, select, textarea, [tabindex]:not([tabindex="-1"])');
        if (!focusable) add('error', '2.1.1', 'scrolling region without keyboard access: ' + describe(el));
        else if (el.tabIndex >= 0 && !(el.getAttribute('aria-label') || el.getAttribute('aria-labelledby')))
            add('error', '4.1.2', 'keyboard scrolling region without a name: ' + describe(el));
    }
    for (const el of document.querySelectorAll('.alert, .banner, .toast, .flash')) {
        if (!visible(el)) continue;
        const live = el.getAttribute('role') || el.getAttribute('aria-live') || (el.closest('[aria-live], [role=status], [role=alert]') ? 'parent' : '');
        if (!live) add('advice', '4.1.3', 'message without a role (status, alert, note): ' + describe(el) + ' "' + el.textContent.trim().slice(0, 40) + '"');
    }
    for (const el of document.querySelectorAll('[aria-labelledby]')) {
        for (const id of el.getAttribute('aria-labelledby').split(/\\s+/).filter(Boolean)) {
            if (!document.getElementById(id)) add('error', '4.1.2', 'aria-labelledby to a missing id (' + id + '): ' + describe(el));
        }
    }
    const ids = {};
    for (const el of document.querySelectorAll('[id]')) ids[el.id] = (ids[el.id] || 0) + 1;
    const twice = Object.keys(ids).filter(id => ids[id] > 1);
    if (twice.length) add('error', '4.1.2', 'duplicate id: ' + twice.slice(0, 6).join(', '));
    return out;
}"""

# The focus after a Tab key: the element, its indicator (outline on it, on a parent or on the
# next element, as the cards and styled boxes set it), and whether it is hidden.
FOCUS_JS = """() => {
    const el = document.activeElement;
    if (!el || el === document.body || el === document.documentElement) return null;
    const outlined = (n) => {
        if (!n || n.nodeType !== 1) return false;
        const s = n.ownerDocument.defaultView.getComputedStyle(n);
        return s.outlineStyle !== 'none' && parseFloat(s.outlineWidth) > 0;
    };
    // A same-origin frame (preview of an in-game page): the focus is in its document, and so
    // is the indicator.
    let inner = el;
    let frame = false;
    if (el.tagName === 'IFRAME') {
        frame = true;
        try {
            const a = el.contentDocument && el.contentDocument.activeElement;
            if (a && a !== el.contentDocument.body && a !== el.contentDocument.documentElement) inner = a;
        } catch (e) { /* another origin */ }
    }
    let ring = outlined(inner) || outlined(inner.nextElementSibling) || (frame && inner === el);
    for (let p = inner.parentElement, i = 0; p && i < 4 && !ring; p = p.parentElement, i++) ring = outlined(p);
    const r = el.getBoundingClientRect();
    let d = el.tagName.toLowerCase();
    if (el.id) d += '#' + el.id;
    else if (el.classList.length) d += '.' + [...el.classList].slice(0, 2).join('.');
    const name = (el.getAttribute('aria-label') || el.textContent || el.getAttribute('name') || el.getAttribute('value') || '').trim().replace(/\\s+/g, ' ').slice(0, 40);
    let hidden = '';
    if (r.width > 0 && r.height > 0) {
        const x = Math.min(Math.max(r.left + r.width / 2, 0), innerWidth - 1), y = Math.min(Math.max(r.top + r.height / 2, 0), innerHeight - 1);
        const top = document.elementFromPoint(x, y);
        const apart = !!top && !(el.contains(top) || top.contains(el) || (el.labels && [...el.labels].some(l => l.contains(top))) ||
            (el.nextElementSibling && el.nextElementSibling.contains(top)) || (el.parentElement && el.parentElement.contains(top)));
        if (apart) {
            // Hidden entirely by a fixed or sticky element (top bar, bottom bar)?
            let cover = top;
            while (cover && !/(fixed|sticky)/.test(getComputedStyle(cover).position)) cover = cover.parentElement;
            if (cover) {
                const c = cover.getBoundingClientRect();
                if (c.left <= r.left && c.right >= r.right && c.top <= r.top && c.bottom >= r.bottom)
                    hidden = cover.tagName.toLowerCase() + (cover.classList.length ? '.' + cover.classList[0] : '');
            }
        }
    }
    const editor = el.matches('textarea[data-json]');
    // The hint of a JSON editor, in either language of the admin.
    const advised = editor && (el.getAttribute('aria-describedby') || '').split(/\\s+/).some(id => /Escape|Échap/.test((document.getElementById(id) || {textContent: ''}).textContent));
    return {d, name, ring, zero: r.width === 0 || r.height === 0, hidden, skip: el.classList.contains('skip-link'), editor, advised, frame,
            key: d + '|' + name + '|' + Math.round(r.left + scrollX) + '|' + Math.round(r.top + scrollY)};
}"""

# Reduced width: horizontal scrolling, and what overflows without being able to scroll.
REFLOW_JS = """() => {
    const doc = document.documentElement;
    const out = {scroll: doc.scrollWidth - doc.clientWidth, cut: []};
    for (const el of document.querySelectorAll('body *')) {
        const r = el.getBoundingClientRect();
        if (r.width === 0 || r.height === 0 || r.right <= innerWidth + 1) continue;
        const s = getComputedStyle(el);
        if (s.position === 'fixed' || s.visibility === 'hidden' || el.closest('.visually-hidden, [hidden], dialog:not([open])')) continue;
        let scroller = false, clipped = false, unseen = false;
        for (let p = el.parentElement; p && p !== document.body; p = p.parentElement) {
            const ps = getComputedStyle(p);
            // Hidden for the eye only, as .visually-hidden is (a table's header row on a phone).
            if (ps.clipPath === 'inset(50%)' && p.getBoundingClientRect().width <= 1) { unseen = true; break; }
            if (/(auto|scroll)/.test(ps.overflowX)) { scroller = true; break; }
            if (/(hidden|clip)/.test(ps.overflowX) && p.getBoundingClientRect().right <= innerWidth + 1) { clipped = true; break; }
        }
        if (scroller || unseen) continue;
        if (clipped && !(el.textContent || '').trim()) continue;
        let d = el.tagName.toLowerCase();
        if (el.id) d += '#' + el.id;
        else if (el.classList.length) d += '.' + [...el.classList].slice(0, 2).join('.');
        out.cut.push(d + (clipped ? ' (cut)' : '') + ' +' + Math.round(r.right - innerWidth) + 'px');
        if (out.cut.length >= 5) break;
    }
    return out;
}"""

MOTION_JS = """() => {
    const out = [];
    for (const a of document.getAnimations()) {
        const t = a.effect && a.effect.getComputedTiming ? a.effect.getComputedTiming() : null;
        if (!t) continue;
        const total = t.iterations === Infinity ? Infinity : (t.duration || 0) * (t.iterations || 1);
        if (total > 50) {
            const el = a.effect.target;
            out.push((el ? el.tagName.toLowerCase() + (el.classList.length ? '.' + el.classList[0] : '') : '?') + ' ' + (a.animationName || a.transitionProperty || '') + ' ' + (total === Infinity ? 'endless' : Math.round(total) + ' ms'));
        }
    }
    return out.slice(0, 5);
}"""

LINKS_JS = """() => [...document.querySelectorAll('a[href]')].filter(a => !a.hasAttribute('download') && a.target !== '_blank')
    .map(a => { try { const u = new URL(a.href); return u.origin === location.origin ? u.pathname + u.search : null; } catch (e) { return null; } })
    .filter(Boolean)"""


def split(href):
    """urlsplit of a path of the site, even if it starts with "//" (the WebView's addresses)."""
    return urlsplit("http://site" + href)


def goto(page, url, wait="load"):
    """page.goto that respects the rate limiter of the public site (429: wait, ask again)."""
    resp = None
    for _ in range(8):
        resp = page.goto(url, wait_until=wait)
        if resp is None or resp.status != 429:
            return resp
        page.wait_for_timeout(1300)
    return resp


def pattern(href):
    """The shape of an address: the numbers and identifiers of the path are replaced, the
    parameters reduced to their names (a tab or a view keeps its value)."""
    parts = split(href)
    segs = []
    for seg in parts.path.split("/"):
        if re.fullmatch(r"\d+", seg):
            seg = "{n}"
        elif re.fullmatch(r"[A-Za-z0-9_-]*\d[A-Za-z0-9_-]*", seg) and len(seg) >= 6:
            seg = "{id}"
        elif re.fullmatch(r"[A-Za-z0-9]{8}", seg) and re.search(r"[A-Z]", seg) and re.search(r"[a-z]", seg):
            seg = "{id}"  # the identifier of a player (eight characters, mixed case)
        segs.append(seg)
    path = "/".join(segs)
    if path.startswith("/overlay/file/"):
        path = "/overlay/file/{path}"
    keys = []
    for key, value in sorted(parse_qsl(parts.query, keep_blank_values=True)):
        keys.append(f"{key}={value}" if key in ("tab", "view", "lang", "kind") else key)
    return path + ("?" + "&".join(keys) if keys else "")


SKIP = re.compile(r"^/(static|content|logout)\b|/export|\.csv|\.json$|/download|/download|^/restart")


def crawl(page, base, starts, limit, per_path=3):
    """Follows the same-origin links from starts; returns [(address, shape)], one example per shape."""
    seen, order, by_path = set(), [], {}
    queue = list(starts)
    while queue and len(order) < limit:
        href = queue.pop(0)
        form = pattern(href)
        if form in seen or SKIP.search(split(href).path):
            continue
        path_form = form.split("?")[0]
        if by_path.get(path_form, 0) >= per_path:
            continue
        seen.add(form)
        try:
            resp = goto(page, base + href, "domcontentloaded")
        except Exception as err:  # download, page that does not answer
            note(f"link not followed {href}: {str(err).splitlines()[0][:120]}")
            continue
        if resp is None or resp.status != 200 or "text/html" not in resp.headers.get("content-type", ""):
            if resp is not None and resp.status >= 500:
                check(False, f"{href}: status {resp.status}")
            continue
        if urlsplit(page.url).path != split(href).path and pattern(urlsplit(page.url).path) in seen:
            continue  # redirected to a page already seen
        by_path[path_form] = by_path.get(path_form, 0) + 1
        order.append((href, form))
        for link in page.evaluate(LINKS_JS):
            if pattern(link) not in seen:
                queue.append(link)
    return order


def tab_walk(page, space, limit=70):
    """Follows the Tab key from the top of the page; returns the findings and the number of stops."""
    findings = []
    # The keyboard's starting point goes back to the top of the page, even if a field took the
    # focus on opening (autofocus, first field in error).
    page.evaluate("""() => {
        const start = document.createElement('span');
        start.tabIndex = -1;
        document.body.prepend(start);
        start.focus();
        start.remove();
        window.scrollTo(0, 0);
    }""")
    seen = []
    repeats = 0
    for index in range(limit):
        page.keyboard.press("Tab")
        info = page.evaluate(FOCUS_JS)
        if info is None:
            break  # the focus left the page: end of the order
        if seen and info["key"] == seen[-1]:
            # The same element: the segments of a date field, the content of a frame, or a JSON
            # editor where Tab indents (the way out, Escape, must be said next to the field).
            repeats += 1
            if info["editor"]:
                if not info["advised"]:
                    findings.append(["error", "2.1.2", f"JSON editor {info['d']}: Tab is taken, and the keyboard way out (Escape) is not said"])
                page.keyboard.press("Escape")  # gives the focus back to the page; the next Tab starts again from the field
                continue
            if repeats > (80 if info["frame"] else 14):
                findings.append(["error", "2.1.2", f"the focus stays on {info['d']} \"{info['name']}\" (keyboard trap)"])
                break
            continue
        repeats = 0
        if info["key"] in seen:
            if info["key"] == seen[0] and len(seen) > 1:
                break  # back to the first element
            findings.append(["error", "2.1.2", f"the focus comes back to {info['d']} \"{info['name']}\" without going round (trap?)"])
            break
        seen.append(info["key"])
        if len(seen) == 1 and space != "game" and not info["skip"]:
            findings.append(["error", "2.4.1", f"the first keyboard stop is not the skip link but {info['d']}"])
        if info["zero"]:
            findings.append(["error", "2.4.7", f"focus on an element without area: {info['d']} \"{info['name']}\""])
        elif not info["ring"]:
            findings.append(["error", "2.4.7", f"focus without a visible indicator: {info['d']} \"{info['name']}\""])
        elif info["hidden"]:
            findings.append(["error", "2.4.11", f"focus entirely hidden by {info['hidden']}: {info['d']} \"{info['name']}\""])
    return findings, len(seen)


def audit_page(page, space, label, widths, keyboard=True, motion=None):
    """All the checks of an open page; returns its report entry."""
    entry = {"page": label, "url": page.url, "title": page.title(), "axe": [], "practice": [], "findings": []}
    # Entrance animations (the home page's hero fades in) end before the contrast is measured;
    # the endless ones (a slowly turning summon circle) are left running.
    page.evaluate("""() => Promise.race([new Promise(r => setTimeout(r, 3000)), Promise.all(document.getAnimations()
        .filter(a => a.effect && a.effect.getComputedTiming().iterations !== Infinity)
        .map(a => a.finished.catch(() => null)))])""")
    if os.path.exists(AXE):
        page.add_script_tag(path=AXE)
        result = page.evaluate(AXE_JS)
        entry["axe"], entry["practice"] = result["wcag"], result["practice"]
    entry["findings"] += page.evaluate(STRUCTURE_JS, space)
    if keyboard:
        found, stops = tab_walk(page, space)
        entry["findings"] += found
        entry["keyboard_stops"] = stops
    size = page.viewport_size
    for width, height, sc, name in widths:
        page.set_viewport_size({"width": width, "height": height})
        page.wait_for_timeout(60)
        flow = page.evaluate(REFLOW_JS)
        if flow["scroll"] > 1:
            entry["findings"].append(["error", sc, f"{name}: horizontal scrolling of {flow['scroll']} px"])
        if flow["cut"]:
            entry["findings"].append(["error", sc, f"{name}: overflowing content: " + "; ".join(flow["cut"])])
    page.set_viewport_size(size)
    if motion is not None:
        moving = motion.evaluate(MOTION_JS)
        if moving:
            entry["findings"].append(["error", "2.3.3", "reduced motion asked for, lasting animation: " + "; ".join(moving)])
    return entry


def record(space, entry):
    report["areas"].setdefault(space, []).append(entry)
    serious = [v for v in entry["axe"]]
    errors = [c for c in entry["findings"] if c[0] == "error"]
    for v in serious:
        check(False, f"axe {space} {entry['page']}: {v['id']} ({v['impact']}, {v['nodes']} node(s)) {v['targets'][:2]}")
    for c in errors:
        check(False, f"{space} {entry['page']}: [{c[1]}] {c[2]}")
    print(f"audit {space} {entry['page']}: {len(serious)} axe violation(s), {len(errors)} error(s), "
          f"{len(entry['findings']) - len(errors)} advice", flush=True)


def login(page):
    page.goto(ADMIN + "/login")
    page.fill("#login", "admin")
    page.fill("#password", INITIAL)
    page.click("button[type=submit]")
    page.wait_for_url("**/password")
    page.fill("#new", NEW_PASSWORD)
    page.fill("#confirm", NEW_PASSWORD)
    page.click("form[action='/password'] button[type=submit]")
    page.wait_for_url("**/?ok=password")


def interaction(name, ok, detail=""):
    report["interactions"].append({"test": name, "passed": bool(ok), "detail": detail})
    check(ok, f"interaction: {name}" + (f" ({detail})" if detail else ""))


ACTIVE_JS = "() => { const e = document.activeElement; return e ? (e.id ? '#' + e.id : e.tagName.toLowerCase() + '.' + [...e.classList].join('.')) : ''; }"

# The bounties (docs/web/public-site.md): the public page /bounty exists only if the admin
# enables it. The audit opens it, with its automatic section and three bounties (one per
# state, a long list, a link), so that the page and its management are audited like the
# others: the admin area therefore runs before the public site.
BOUNTIES = {"format": "bf-bounties", "version": 1, "bounties": [
    {"code": "AUDIT-1", "category": "battles", "state": "wanted", "priority": "high",
     "en": {"title": "A notice for the accessibility audit", "what": "A **wanted** notice.", "where": "Everywhere.",
            "look": "- captures\n- files", "accept": "Originals.", "found": "Nothing."},
     "fr": {"title": "Un avis pour l'audit d'accessibilité", "what": "Un avis **recherché**.", "look": "- des captures\n- des fichiers"},
     "list": [f"line {i}" for i in range(1, 31)],
     "links": [{"label": "A source", "url": "https://example.org/source"}]},
    {"code": "AUDIT-2", "category": "units", "state": "partial", "priority": "medium", "en": {"title": "A notice found in part"}, "list": ["a", "b"]},
    {"code": "AUDIT-3", "category": "tables", "state": "found", "priority": "low", "fr": {"title": "Un avis trouvé"}},
]}


def enable_bounty(page):
    """Enables the bounties page and its automatic section, then imports three bounties."""
    page.goto(ADMIN + "/public-site")
    page.evaluate("document.querySelectorAll('main details').forEach(d => { d.open = true; })")
    if page.locator("#bounty-enabled-en").count() == 0:
        note("bounties: switch missing from \"Public site\" (site in French by default?); /bounty is not audited")
        return
    page.select_option("#bounty-enabled-en", "true")
    page.select_option("#bounty-auto-en", "true")
    with page.expect_navigation():
        page.click("form[data-focus-first-error] button[value=save]")
    page.goto(ADMIN + "/bounties/import?new=1")
    page.fill("#import-text", json.dumps(BOUNTIES))
    with page.expect_navigation():
        page.click("form[action='/bounties/import'] button[type=submit]")
    with page.expect_navigation():
        page.click("form[action='/bounties/import/apply'] button[type=submit]")
    interaction("bounties: page enabled, three bounties imported", "done=import" in page.url, page.url)


def admin_space(browser, context):
    # Before the login: the login page and its rejection.
    ctx = context(1280, 900)
    page = ctx.new_page()
    wide = [(320, 640, "1.4.10", "320 px"), (640, 450, "1.4.4", "zoom 200 % (640 px)")]
    page.goto(ADMIN + "/login")
    record("admin", audit_page(page, "admin", "/login", wide))
    page.fill("#login", "admin")
    page.fill("#password", "a wrong password")
    page.click("button[type=submit]")
    alert = page.locator("[role=alert]")
    interaction("login rejected: message in an alert region", alert.count() >= 1 and "Wrong" in alert.first.inner_text(),
                page.evaluate(ACTIVE_JS))
    record("admin", audit_page(page, "admin", "/login (rejection)", [], keyboard=False))
    page.fill("#login", "admin")
    page.fill("#password", INITIAL)
    page.click("button[type=submit]")
    page.wait_for_url("**/password")
    record("admin", audit_page(page, "admin", "/password (forced change)", wide))
    # A password too short: the error is tied to the field.
    page.fill("#new", "short")
    page.fill("#confirm", "short")
    page.click("form[action='/password'] button[type=submit]")
    invalid = page.locator("[aria-invalid=true]")
    described = invalid.count() >= 1 and page.evaluate(
        "() => [...document.querySelectorAll('[aria-invalid=true]')].every(e => (e.getAttribute('aria-describedby') || '').split(/\\s+/)"
        ".some(id => document.getElementById(id) && document.getElementById(id).textContent.trim()))")
    interaction("password rejected: field marked in error, message tied", described, page.evaluate(ACTIVE_JS))
    record("admin", audit_page(page, "admin", "/password (rejection)", [], keyboard=False))
    page.fill("#new", NEW_PASSWORD)
    page.fill("#confirm", NEW_PASSWORD)
    page.click("form[action='/password'] button[type=submit]")
    page.wait_for_url("**/?ok=password")
    state = ctx.storage_state()
    rctx = browser.new_context(viewport={"width": 1280, "height": 900}, storage_state=state, bypass_csp=True, locale="en-US",
                               reduced_motion="reduce")
    rpage = rctx.new_page()

    # The bounties page, off on a fresh stack: opened before the audit.
    enable_bounty(page)

    # Each page of the admin, through its links.
    pages = crawl(page, ADMIN, ["/"], MAX_PAGES)
    note(f"admin: {len(pages)} page(s) found through the links")
    confirm_page = None
    for href, form in pages:
        resp = goto(page, ADMIN + href)
        if resp is None or resp.status != 200:
            check(False, f"admin {href}: status {resp.status if resp else '?'} at the audit")
            continue
        goto(rpage, ADMIN + href)
        record("admin", audit_page(page, "admin", form, wide, motion=rpage))
        if confirm_page is None and page.locator("form[data-confirm] button[type=submit]:not([disabled]) >> visible=true").count() > 0:
            confirm_page = href

    # Form error in a module: the Frontier Hunter event rejected next to its field.
    page.goto(ADMIN + "/challenges/frontier-hunter/event")
    if page.locator("#event").count() == 1:
        page.fill("#event", "999999")
        with page.expect_navigation():
            page.click("#choice .form-actions button[name=op][value=check]")
        ok = page.get_attribute("#event", "aria-invalid") == "true" and "event-err" in (page.get_attribute("#event", "aria-describedby") or "") \
            and page.locator("#event-err").inner_text().strip() != ""
        interaction("form rejected: field in error tied to its message", ok)
        page.wait_for_timeout(200)
        focus = page.evaluate(ACTIVE_JS)
        interaction("form rejected: the focus goes to the error summary or to the first faulty field",
                    focus in ("#event",) or "error" in focus or "err" in focus, focus)
        record("admin", audit_page(page, "admin", "/challenges/frontier-hunter/event (rejection)", wide))

    # Confirmation dialog: focus on opening, Escape, focus back.
    if confirm_page:
        page.goto(ADMIN + confirm_page)
        button = page.locator("form[data-confirm] button[type=submit]:not([disabled]) >> visible=true").first
        button.focus()
        page.keyboard.press("Enter")
        try:
            page.wait_for_selector("dialog[open] #confirm-ok", timeout=3000)
            inside = page.evaluate("() => !!document.activeElement.closest('dialog[open]')")
            named = page.evaluate("() => { const d = document.querySelector('dialog[open]'); return !!(d.getAttribute('aria-label') || "
                                  "(d.getAttribute('aria-labelledby') && document.getElementById(d.getAttribute('aria-labelledby')))); }")
            interaction("confirmation dialog: focus in the dialog on opening", inside, page.evaluate(ACTIVE_JS))
            interaction("confirmation dialog: it has a name", named)
            entry = audit_page(page, "admin", f"{pattern(confirm_page)} (confirmation dialog)", [], keyboard=False)
            record("admin", entry)
            # Tab stays in the dialog.
            # Modal dialog: the rest of the page is inert; outside the dialog, the focus can
            # only go to the browser window (document.body).
            trapped = True
            for _ in range(6):
                page.keyboard.press("Tab")
                trapped = trapped and page.evaluate(
                    "() => !!document.activeElement.closest('dialog[open]') || document.activeElement === document.body")
            interaction("confirmation dialog: Tab stays in the dialog", trapped)
            page.keyboard.press("Escape")
            page.wait_for_timeout(200)
            closed = page.locator("dialog[open]").count() == 0
            back = page.evaluate("() => document.activeElement && document.activeElement.matches('form[data-confirm] button[type=submit]')")
            interaction("confirmation dialog: Escape closes it", closed)
            interaction("confirmation dialog: the focus comes back to the button", back, page.evaluate(ACTIVE_JS))
        except Exception as err:
            interaction("confirmation dialog: opens with the keyboard", False, str(err).splitlines()[0][:120])
    else:
        note("no page with a confirmation form on this stack")

    # Mobile menu: opening with the keyboard, focus inside, Escape, focus back.
    mctx = browser.new_context(viewport={"width": 375, "height": 812}, device_scale_factor=2, is_mobile=True, has_touch=True,
                               storage_state=state, bypass_csp=True, locale="en-US")
    mp = mctx.new_page()
    mp.goto(ADMIN + "/")
    mp.focus(".menu-btn")
    mp.keyboard.press("Enter")
    mp.wait_for_timeout(300)
    opened = mp.evaluate("document.getElementById('nav-dialog').open")
    interaction("mobile menu: opens with the keyboard", opened)
    interaction("mobile menu: focus in the menu", mp.evaluate("() => !!document.activeElement.closest('#nav-dialog')"), mp.evaluate(ACTIVE_JS))
    interaction("mobile menu: the button announces its state (aria-expanded or aria-haspopup)",
                mp.evaluate("() => { const b = document.querySelector('.menu-btn'); return b.hasAttribute('aria-expanded') || b.hasAttribute('aria-haspopup'); }"))
    record("admin", audit_page(mp, "admin", "/ (mobile menu open, 375 px)", [], keyboard=False))
    mp.keyboard.press("Escape")
    mp.wait_for_timeout(300)
    interaction("mobile menu: Escape closes it", not mp.evaluate("document.getElementById('nav-dialog').open"))
    interaction("mobile menu: the focus comes back to the button", mp.evaluate("() => document.activeElement.matches('.menu-btn')"), mp.evaluate(ACTIVE_JS))
    # The pages at 375 px: targets and structure (axe), on a sample per section.
    sample = [href for href, form in pages if form.count("/") <= 1][:14]
    for href in sample:
        resp = mp.goto(ADMIN + href, wait_until="load")
        if resp is not None and resp.status == 200:
            record("admin", audit_page(mp, "admin", f"{pattern(href)} (375 px)", [], keyboard=False))
    mctx.close()
    rctx.close()
    ctx.close()


def public_space(browser, context):
    ctx = context(1280, 900)
    page = ctx.new_page()
    rctx = context(1280, 900, reduced=True)
    rpage = rctx.new_page()
    wide = [(320, 640, "1.4.10", "320 px"), (640, 450, "1.4.4", "zoom 200 % (640 px)")]
    pages = crawl(page, GAME, ["/", "/?lang=fr"], MAX_PAGES, per_path=2)
    pages = [(h, f) for h, f in pages if "/bf/" not in split(h).path]
    note(f"public site: {len(pages)} page(s) found through the links")
    for href, form in pages:
        resp = goto(page, GAME + href)
        if resp is None or resp.status != 200:
            check(False, f"public site {href}: status {resp.status if resp else '?'} at the audit")
            continue
        goto(rpage, GAME + href)
        rpage.wait_for_timeout(120)
        record("public site", audit_page(page, "public", form, wide, motion=rpage))
    # At 375 px (mobile): axe and structure on an example of each page shape.
    mctx = context(375, 812, mobile=True)
    mp = mctx.new_page()
    done = set()
    for href, form in pages:
        short = form.split("?")[0]
        if short in done or "lang=fr" in form:
            continue
        done.add(short)
        resp = goto(mp, GAME + href)
        if resp is not None and resp.status == 200:
            record("public site", audit_page(mp, "public", f"{form} (375 px)", [], keyboard=False))
    # The not-found pages of the site (an unknown unit, gate or text page, a malformed path under
    # one of the site's prefixes): pages of the site, with their landmarks. Paths outside the
    # site's prefixes keep the game server's answer and are not audited.
    for missing in ("/units/999999999", "/gates/999999999", "/p/not-found", "/units/abc", "/p/"):
        resp = goto(page, GAME + missing)
        check(resp is not None and resp.status == 404, f"{missing}: status {resp.status if resp else '?'}")
        if resp is not None and "text/html" in resp.headers.get("content-type", ""):
            record("public site", audit_page(page, "public", f"{missing} (404)", wide))
    mctx.close()
    rctx.close()
    ctx.close()


def game_space(browser, context):
    ctx = context(320, 464, mobile=True)
    rctx = context(320, 464, mobile=True, reduced=True)
    ident = f"friendId={FRIEND}&os=2"
    pages = [("news", f"//bf/web/notice/indexCtrl.php?{ident}"),
             ("credits", f"//bf/web/info/html/credit.html?{ident}"),
             ("terms", "/bf/web/terms.htm"),
             ("contact", f"/bf/web/contact?contact_id=&model=Pixel%207&handle_name=Ada&player_id={FRIEND}&{ident}"),
             ("contact without parameters", "/bf/web/contact"),
             ("referral", f"//bf/web/friend.php?friend_id={FRIEND}"),
             ("Frontier Hunter: ranking", f"//bf/web/frontier_hunter/html/index.php?friendId={FRIEND}&frohunId=97&frohunInfo=1&os=2"),
             ("Frontier Hunter: second button", f"//bf/web/frontier_hunter/html/index.php?friendId={FRIEND}&frohunId=97&frohunInfo=2&os=2"),
             ("slot machine", f"/bf/web/slots/html/index.php?{ident}"),
             ("gates: list", f"/bf/web/gacha/html/index.php?{ident}")]
    page = ctx.new_page()
    rpage = rctx.new_page()
    narrow = [(300, 464, "1.4.10", "300 px")]
    seen = set()
    queue = list(pages)
    while queue:
        name, path = queue.pop(0)
        resp = goto(page, GAME + path)
        if resp is None or resp.status != 200 or "text/html" not in resp.headers.get("content-type", ""):
            note(f"in-game page {name}: status {resp.status if resp else '?'}")
            continue
        goto(rpage, GAME + path)
        entry = audit_page(page, "game", name, narrow, motion=rpage)
        # Text enlarged to 200 % in the WebView (Android's text size setting): the base size
        # doubled, the width kept.
        page.evaluate("() => { document.documentElement.style.fontSize = '200%'; }")
        page.wait_for_timeout(80)
        flow = page.evaluate(REFLOW_JS)
        if flow["scroll"] > 1:
            entry["findings"].append(["error", "1.4.4", f"text at 200 %: horizontal scrolling of {flow['scroll']} px"])
        if flow["cut"]:
            entry["findings"].append(["error", "1.4.4", "text at 200 %: overflowing content: " + "; ".join(flow["cut"])])
        page.evaluate("() => { document.documentElement.style.fontSize = ''; }")
        record("in-game pages", entry)
        # The linked pages (tabs, a gate, an announcement): one example per shape.
        for link in page.evaluate(LINKS_JS):
            form = pattern(link)
            if form not in seen and "/bf/web/" in link and len(seen) < 24:
                seen.add(form)
                queue.append((f"{name} → {form}"[:90], link))
    rctx.close()
    ctx.close()


def summary():
    lines = []
    for space, entries in report["areas"].items():
        rules, errors, advice, practice = {}, {}, {}, {}
        for e in entries:
            for v in e["axe"]:
                rules[v["id"]] = rules.get(v["id"], 0) + 1
            for v in e["practice"]:
                practice[v["id"]] = practice.get(v["id"], 0) + 1
            for level, sc, text in e["findings"]:
                key = f"[{sc}] " + re.sub(r"\d+", "N", text.split(": ")[0])[:70]
                (errors if level == "error" else advice)[key] = (errors if level == "error" else advice).get(key, 0) + 1
        lines.append(f"{space}: {len(entries)} page(s); axe WCAG {json.dumps(rules, ensure_ascii=False)}; "
                     f"errors {json.dumps(errors, ensure_ascii=False)}; advice {json.dumps(advice, ensure_ascii=False)}; "
                     f"best practices {json.dumps(practice, ensure_ascii=False)}")
    report["summary"] = lines
    for line in lines:
        print("summary:", line, flush=True)


def main():
    os.makedirs(OUT, exist_ok=True)
    relay(9091, HOST, 9091)
    with sync_playwright() as pw:
        browser = pw.chromium.launch()

        def context(width, height, mobile=False, reduced=False):
            # bypass_csp: only to inject axe-core; the pages keep their CSP.
            return browser.new_context(viewport={"width": width, "height": height}, device_scale_factor=2 if mobile else 1,
                                       is_mobile=mobile, has_touch=mobile, bypass_csp=True, locale="en-US",
                                       timezone_id="Europe/Paris", reduced_motion="reduce" if reduced else "no-preference")

        try:
            # The admin first: it enables the bounties page, which the audit of the public site
            # then finds through its links.
            if ONLY in ("", "admin"):
                admin_space(browser, context)
            if ONLY in ("", "game", "jeu"):  # "jeu": the former name of the area
                game_space(browser, context)
            if ONLY in ("", "public"):
                public_space(browser, context)
        finally:
            summary()
            with open(os.path.join(OUT, f"{PREFIX}report.json"), "w") as f:
                json.dump(report, f, ensure_ascii=False, indent=1)
            browser.close()
    pages = sum(len(v) for v in report["areas"].values())
    print(f"{pages} page(s) audited, {len(failures)} failure(s)", flush=True)
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
