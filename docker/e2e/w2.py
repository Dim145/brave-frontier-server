"""Browser test of batch W2 (catalog, searches, "This week"), Playwright in a container.

Started by scripts/web-e2e.sh (BF_E2E_SCRIPT=docker/e2e/w2.py) in the pinned Playwright image,
on the Docker network of a stack whose admin has never been used (initial "admin" account).
As in docker/e2e/run.py, a local TCP relay presents the admin to the browser as an SSH tunnel
would (127.0.0.1:9091).

Flow:
  1. admin (in English): login of the initial account, forced change; home page ("Now in
     the game": featured gates, event, Vortex; server details: active over 24 h);
  2. search: empty page (the catalog in figures), "vargas" in the whole catalog, a single
     kind, the players, the JSON of the pickers, the unit picker of the gallery (search while
     typing, thumbnails);
  3. the same pages on tablet and mobile (no horizontal scrolling);
  4. public site: "This week" of the home page in English and in French, status (active 24 h);
  5. axe-core (WCAG 2.2 AA) on the key pages: serious or critical violations counted.

Variables: BF_E2E_HOST, BF_E2E_ADMIN_PASSWORD, BF_E2E_NEW_PASSWORD, BF_E2E_PREFIX (w2-),
BF_E2E_OUT (/out). Exit code 0 if everything passes.
"""
import json
import os
import socket
import sys
import threading

from playwright.sync_api import sync_playwright

HOST = os.environ.get("BF_E2E_HOST", "bfserver")
GAME = f"http://{HOST}:8080"
ADMIN = "http://127.0.0.1:9091"
INITIAL = os.environ.get("BF_E2E_ADMIN_PASSWORD", "")
NEW_PASSWORD = os.environ.get("BF_E2E_NEW_PASSWORD", "Browser test of the W2 catalog")
PREFIX = os.environ.get("BF_E2E_PREFIX", "w2-")
OUT = os.environ.get("BF_E2E_OUT", "/out")
AXE = "/vendor/axe.min.js"

failures = []
report = {"pages": [], "axe": {}, "failures": failures, "notes": []}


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


def note(message):
    report["notes"].append(message)
    print("note:", message, flush=True)


def shot(page, name, full=True, clip=None):
    path = os.path.join(OUT, f"{PREFIX}{name}.png")
    if clip is not None:
        page.screenshot(path=path, clip=clip)
    else:
        page.screenshot(path=path, full_page=full)
    report["pages"].append({"capture": os.path.basename(path), "url": page.url})
    print("capture", os.path.basename(path), flush=True)


def no_horizontal_scroll(page, label):
    width = page.evaluate("document.documentElement.scrollWidth - document.documentElement.clientWidth")
    check(width <= 1, f"{label}: horizontal scrolling of {width} px")


def broken_images(page, selector):
    """The broken images (loaded without pixels), after a scroll that loads the lazy ones."""
    page.evaluate("window.scrollTo(0, document.body.scrollHeight)")
    page.wait_for_load_state("networkidle")
    page.wait_for_timeout(300)
    page.evaluate("window.scrollTo(0, 0)")
    return page.evaluate(f"[...document.querySelectorAll({json.dumps(selector)})].filter(i => i.complete && i.naturalWidth === 0).length")


def axe(page, label):
    if not os.path.exists(AXE):
        return
    page.add_script_tag(path=AXE)
    result = page.evaluate("""async () => {
        const r = await axe.run(document, {runOnly: {type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21aa', 'wcag22aa']}});
        return r.violations.map(v => ({id: v.id, impact: v.impact, nodes: v.nodes.length,
            targets: v.nodes.slice(0, 3).map(n => n.target.join(' '))}));
    }""")
    serious = [v for v in result if v["impact"] in ("serious", "critical")]
    report["axe"][label] = result
    check(not serious, f"axe {label}: {json.dumps(serious, ensure_ascii=False)}")


def main():
    os.makedirs(OUT, exist_ok=True)
    relay(9091, HOST, 9091)
    with sync_playwright() as pw:
        browser = pw.chromium.launch()

        def context(width, height, mobile=False, state=None):
            # bypass_csp: only to inject axe-core; the pages keep their CSP.
            return browser.new_context(viewport={"width": width, "height": height}, device_scale_factor=2 if mobile else 1,
                                       is_mobile=mobile, has_touch=mobile, bypass_csp=True, locale="fr-FR",
                                       timezone_id="Europe/Paris", storage_state=state)

        # 1. Admin: login, forced change, dashboard.
        ctx = context(1280, 900)
        page = ctx.new_page()
        page.goto(ADMIN + "/login")
        page.fill("#login", "admin")
        page.fill("#password", INITIAL)
        page.click("button[type=submit]")
        page.wait_for_url("**/password")
        page.fill("#new", NEW_PASSWORD)
        page.fill("#confirm", NEW_PASSWORD)
        page.click("form[action='/password'] button[type=submit]")
        page.wait_for_url("**/?ok=password")
        page.goto(ADMIN + "/")
        content = page.content()
        check("Active over 24 h" in content, "dashboard: active over 24 h")
        check("This week" in content, "dashboard: this week")
        gates = page.locator(".scene-gates li").count()
        if check(gates > 0 or "No featured gate this week" in content, "dashboard: featured gates or message"):
            note(f"dashboard: {gates} featured gate(s)")
        images = page.locator(".scene-gates img").count()
        note(f"dashboard: {images} gate image(s) (present in the content)")
        if images:
            broken = broken_images(page, ".scene-gates img")
            check(broken == 0, f"dashboard: {broken} broken gate image(s)")
        check("Event" in content and "Vortex of the day" in content and "6★ selector" in content, "dashboard: event, Vortex, selector")
        shot(page, "admin-dashboard-1280")
        axe(page, "admin-dashboard")

        # 2. Search.
        page.goto(ADMIN + "/search")
        check(page.locator("form[role=search]").count() == 1, "search: form")
        check("What do you want to do, or find?" in page.content(), "search: asks for a task or a name")
        shot(page, "admin-search-1280")
        axe(page, "admin-search")

        page.fill("#q", "vargas")
        page.click("form[role=search] button[type=submit]")
        page.wait_for_url("**/search?q=vargas**")
        rows = page.locator("section[aria-labelledby=title-units] tbody tr").count()
        check(rows > 0, "search \"vargas\": units")
        thumbs = page.locator(".search-table img").count()
        note(f"search \"vargas\": {rows} unit(s), {thumbs} thumbnail(s)")
        if thumbs:
            broken = broken_images(page, ".search-table img")
            check(broken == 0, f"search: {broken} broken thumbnail(s)")
        shot(page, "admin-search-vargas-1280")
        axe(page, "admin-search-vargas")

        page.goto(ADMIN + "/search/gates?q=summon")
        check(page.locator("select#in option[value=gates][selected]").count() == 1, "search of one kind: choice kept")
        shot(page, "admin-search-gates-1280")

        # Players: the first player of the database, by their id.
        page.goto(ADMIN + "/search?in=players&q=a")
        players = page.locator("section[aria-labelledby=title-players] tbody tr").count()
        note(f"search of players \"a\": {players} result(s)")
        shot(page, "admin-search-players-1280")

        # The JSON of the pickers.
        data = page.evaluate("""async () => {
            const r = await fetch('/search/units?q=varg', {headers: {Accept: 'application/json'}});
            return {status: r.status, type: r.headers.get('content-type'), items: await r.json()};
        }""")
        check(data["status"] == 200 and data["type"].startswith("application/json"), f"JSON: {data['status']} {data['type']}")
        items = data["items"]
        check(len(items) > 0 and all(set(it) <= {"id", "label", "sub", "thumb"} for it in items), f"JSON: {items[:2]}")
        note(f"JSON \"varg\": {len(items)} unit(s), {sum(1 for it in items if it.get('thumb'))} thumbnail(s)")

        # The unit picker of the gallery: search while typing.
        page.goto(ADMIN + "/styleguide")
        picker = page.locator("#sg-picker")
        picker.scroll_into_view_if_needed()
        picker.fill("")
        picker.type("varg", delay=40)
        page.wait_for_function("document.querySelectorAll('#sg-picker-list [role=option]').length > 0 && !document.getElementById('sg-picker-list').hidden && document.querySelector('#sg-picker-list [role=option]').dataset.value")
        options = page.locator("#sg-picker-list [role=option]").count()
        check(options > 0, "picker: options")
        picker.press("ArrowDown")
        box = page.locator(".picker").first.bounding_box()
        if box:
            shot(page, "admin-picker-1280", clip={"x": max(box["x"] - 16, 0), "y": max(box["y"] - 16, 0),
                                                    "width": min(box["width"] + 32, 1280), "height": 420})
        picker.press("Enter")
        chosen = page.evaluate("document.querySelector('.picker input[type=hidden]').value")
        check(chosen.isdigit(), f"picker: chosen id {chosen!r}")
        state = ctx.storage_state()
        ctx.close()

        # 3. Tablet and mobile.
        for width, height, mobile in ((768, 1024, False), (375, 812, True)):
            c2 = context(width, height, mobile, state)
            p2 = c2.new_page()
            for name, path in (("dashboard", "/"), ("search-vargas", "/search?q=vargas"), ("search", "/search")):
                p2.goto(ADMIN + path)
                no_horizontal_scroll(p2, f"admin {name} {width}")
                shot(p2, f"admin-{name}-{width}")
            c2.close()

        # 4. Public site.
        for width, height, mobile in ((375, 812, True), (768, 1024, False), (1280, 900, False)):
            c3 = context(width, height, mobile)
            p3 = c3.new_page()
            for lang in ("en", "fr"):
                resp = p3.goto(f"{GAME}/?lang=fr" if lang == "fr" else f"{GAME}/")
                check(resp.status == 200 and "set-cookie" not in resp.headers, f"public / {lang}: {resp.status}")
                body = p3.content()
                # The home page of batch W12: the "This week" section and its link to the whole week
                # (the public site in French is asked for with ?lang=fr).
                week = ("This week" in body and "See the whole week" in body) if lang == "en" else \
                    ("Cette semaine" in body and "Voir toute la semaine" in body)
                week = week and p3.locator("a[href^='/week']").count() >= 1
                check(week, f"public {lang} {width}: this week")
                no_horizontal_scroll(p3, f"public {lang} {width}")
                shot(p3, f"public-home-{lang}-{width}")
            if width == 1280:
                p3.goto(f"{GAME}/")
                axe(p3, "public-home")
                p3.goto(f"{GAME}/status")
                check("Active in the last 24 h" in p3.content(), "public: active over 24 h")
                shot(p3, "public-status-1280")
                axe(p3, "public-status")
            c3.close()
        browser.close()

    with open(os.path.join(OUT, f"{PREFIX}report.json"), "w") as f:
        json.dump(report, f, ensure_ascii=False, indent=2)
    print(f"{len(report['pages'])} screenshot(s), {len(failures)} failure(s)", flush=True)
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
