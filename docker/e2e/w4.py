"""Browser test of batch W4 (players), Playwright in a container.

Started by scripts/web-e2e.sh (BF_E2E_SCRIPT=docker/e2e/w4.py) in the pinned Playwright image,
on the Docker network of a stack whose admin has never been used (initial "admin" account)
and whose database holds players (for example the one left by the bfdiff regression). As in
docker/e2e/run.py, a local TCP relay presents the admin to the browser as an SSH tunnel would
(127.0.0.1:9091).

Flow (admin in English):
  1. login of the initial account, forced change;
  2. list of the players (search, filters), then the sheet of the first one: summary and tabs;
  3. writes: gems (+50, then an out-of-bounds rejection without effect), item given directly
     through the item picker, gift sent, level, energy; the player's log;
  4. the search leads to the sheet;
  5. export bf-player/1 (download read back), deletion page, confirmed deletion of another
     player;
  6. key pages on tablet and mobile (no horizontal scrolling); axe-core.

Variables: BF_E2E_HOST, BF_E2E_ADMIN_PASSWORD, BF_E2E_NEW_PASSWORD, BF_E2E_PREFIX (w4-),
BF_E2E_OUT (/out). Exit code 0 if everything passes.
"""
import json
import os
import re
import socket
import sys
import threading

from playwright.sync_api import sync_playwright

HOST = os.environ.get("BF_E2E_HOST", "bfserver")
ADMIN = "http://127.0.0.1:9091"
INITIAL = os.environ.get("BF_E2E_ADMIN_PASSWORD", "")
NEW_PASSWORD = os.environ.get("BF_E2E_NEW_PASSWORD", "Browser test of the W4 players")
PREFIX = os.environ.get("BF_E2E_PREFIX", "w4-")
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


def shot(page, name, full=True):
    path = os.path.join(OUT, f"{PREFIX}{name}.png")
    page.screenshot(path=path, full_page=full)
    report["pages"].append({"capture": os.path.basename(path), "url": page.url})
    print("capture", os.path.basename(path), flush=True)


def no_horizontal_scroll(page, label):
    width = page.evaluate("document.documentElement.scrollWidth - document.documentElement.clientWidth")
    check(width <= 1, f"{label}: horizontal scrolling of {width} px")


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


def text(page, selector):
    loc = page.locator(selector)
    return loc.first.inner_text() if loc.count() else ""


def confirm(page):
    """The confirmation dialog of the script (data-confirm): "ok"."""
    page.wait_for_selector("dialog[open] #confirm-ok")
    page.click("dialog[open] #confirm-ok")


def main():
    os.makedirs(OUT, exist_ok=True)
    relay(9091, HOST, 9091)
    with sync_playwright() as pw:
        browser = pw.chromium.launch()

        def context(width, height, mobile=False, state=None):
            # bypass_csp: only to inject axe-core; the pages keep their CSP.
            return browser.new_context(viewport={"width": width, "height": height}, device_scale_factor=2 if mobile else 1,
                                       is_mobile=mobile, has_touch=mobile, bypass_csp=True, locale="fr-FR",
                                       timezone_id="Europe/Paris", storage_state=state, accept_downloads=True)

        # 1. Login.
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

        # 2. List.
        page.goto(ADMIN + "/players")
        rows = page.locator("table tbody tr").count()
        if not check(rows >= 2, f"list: {rows} player(s), at least two expected"):
            browser.close()
            return finish()
        note(f"list: {rows} player(s) on the first page; {text(page, '#title-list')}")
        shot(page, "list-1280")
        axe(page, "list")
        links = page.locator("table tbody tr th a")
        first_href = links.nth(0).get_attribute("href")
        other_href = links.nth(rows - 1).get_attribute("href")
        first_id = first_href.rsplit("/", 1)[-1]
        other_id = other_href.rsplit("/", 1)[-1]
        note(f"players chosen: {first_id} (writes, export), {other_id} (deletion)")
        page.fill("#q", first_id)
        page.click("form[role=search] button[type=submit]")
        page.wait_for_url("**/players?q=**")
        check(page.locator(f"table tbody tr th a[href='/players/{first_id}']").count() == 1, "search by id")
        page.goto(ADMIN + "/players?level_min=1&sandbox=exclude&active=30d")
        shot(page, "list-filters-1280")

        # Sheet: summary and tabs.
        page.goto(ADMIN + first_href)
        check(page.locator("nav[aria-label='Sections of the sheet'] a[aria-current=page]").count() == 1, "sheet: current tab")
        check("<dt>ID</dt>" in page.content() and first_id in page.content(), "sheet: identity")
        shot(page, "sheet-resume-1280")
        axe(page, "sheet-resume")
        for tab in ("currencies", "units", "items", "gifts", "progression", "account", "audit-log"):
            resp = page.goto(f"{ADMIN}{first_href}/{tab}")
            check(resp.status == 200, f"tab {tab}: {resp.status}")
            shot(page, f"sheet-{tab}-1280")
        page.goto(f"{ADMIN}{first_href}/units")
        units = page.locator("#pl-units > li").count()
        thumbs = page.locator("#pl-units img").count()
        note(f"units: {units} tile(s), {thumbs} thumbnail(s)")
        axe(page, "sheet-units")

        # 3. Writes.
        page.goto(f"{ADMIN}{first_href}/currencies")
        before = page.locator("label[for=gems-val] .subtle").inner_text()
        page.select_option("#gems-op", "add")
        page.fill("#gems-val", "50")
        page.fill("#reason-currencies", "W4 browser test")
        page.click(f"form[action='/players/{first_id}/currencies'] button[type=submit]")
        page.wait_for_url("**/currencies?ok=currencies*")
        after = page.locator("label[for=gems-val] .subtle").inner_text()
        check(page.locator(".receipt").count() == 1 and "More: 50 gems" in text(page, ".receipt"), "gems: receipt with the figures")
        check(page.locator(f".receipt form[action='/players/{first_id}/undo']").count() == 1, "gems: undo offered")
        note(f"gems: {before} → {after}")
        shot(page, "currencies-ok-1280")
        axe(page, "sheet-currencies")
        page.select_option("#gems-op", "set")
        page.evaluate("document.getElementById('gems-val').removeAttribute('max')")
        page.fill("#gems-val", "10000")
        page.click(f"form[action='/players/{first_id}/currencies'] button[type=submit]")
        page.wait_for_load_state()
        check("between 0 and 9999" in page.content(), "gems: out-of-bounds rejection shown")
        check(page.locator("label[for=gems-val] .subtle").inner_text() == after, "gems: the rejection wrote nothing")
        shot(page, "currencies-rejected-1280")

        # Level: EXP added (the game's rule); energy.
        page.fill("#pl-exp", "1")
        page.click(f"form[action='/players/{first_id}/exp'] button[type=submit]")
        page.wait_for_url("**/currencies?ok=exp*")
        check("EXP added" in page.content(), "EXP added")
        page.click(f"form[action='/players/{first_id}/energy'] button[type=submit]")
        page.wait_for_url("**/currencies?ok=energy*")
        check("Energy refilled." in page.content(), "energy refilled")

        # Item: picker, directly.
        page.goto(f"{ADMIN}{first_href}/items")
        picker = page.locator("#pl-item")
        picker.type("cure", delay=40)
        try:
            page.wait_for_function("document.querySelectorAll('#pl-item-list [role=option]').length > 0", timeout=5000)
            picker.press("ArrowDown")
            picker.press("Enter")
            chosen = page.evaluate("document.querySelector('#pl-item + input').value")
        except Exception:  # noqa: BLE001 - catalog without a "cure" item
            chosen = ""
        if not chosen:
            picker.fill("20000")
        note(f"item chosen: {chosen or '20000 (typed)'}")
        page.check("input[name=mode][value=direct]")
        page.select_option("#item-op", "add")
        page.fill("#item-val", "3")
        page.click(f"form[action='/players/{first_id}/items'] button[type=submit]")
        page.wait_for_load_state()
        check("Item changed" in page.content() or "Nothing changed" in page.content(), f"item: {page.url}")
        shot(page, "items-ok-1280")
        axe(page, "sheet-items")

        # Gift.
        page.goto(f"{ADMIN}{first_href}/gifts")
        page.select_option("#pl-type", "gems")
        page.fill("#pl-count", "5")
        page.fill("#pl-text", "W4 test")
        page.click(f"form[action='/players/{first_id}/gifts'] button[type=submit]")
        page.wait_for_url("**/gifts?ok=gift*")
        check("W4 test" in page.content(), "gift: in the box")
        shot(page, "gifts-1280")
        axe(page, "sheet-gifts")

        # The player's log.
        page.goto(f"{ADMIN}{first_href}/audit-log")
        content = page.content()
        for action in ("players.currencies.update", "players.level.update", "players.energy.refill", "players.items.update", "players.gift.send"):
            check(action in content, f"log: {action}")
        check("rejected" in content, "log: the rejection")
        shot(page, "journal-1280")
        axe(page, "sheet-journal")

        # 4. The search leads to the sheet.
        page.goto(f"{ADMIN}/search?in=players&q={first_id}")
        check(page.locator(f"a[href='/players/{first_id}']").count() >= 1, "search: link to the sheet")

        # 5. Export, deletion page, deletion.
        page.goto(f"{ADMIN}{first_href}/account")
        shot(page, "account-1280")
        axe(page, "sheet-account")
        with page.expect_download() as dl:
            page.click(f"form[action='/players/{first_id}/export'] button[type=submit]")
        download = dl.value
        name = download.suggested_filename
        with open(download.path(), encoding="utf-8") as f:
            exported = json.load(f)
        check(re.match(r"bf-player-.+-\d{8}-\d{6}\.json$", name) is not None, f"export: name {name}")
        check(exported.get("format") == "bf-player/1" and len(exported.get("tables", {}).get("user_info", [])) == 1, "export: format")
        lines = sum(len(v) for v in exported.get("tables", {}).values())
        note(f"export {name}: {lines} rows, {len(exported.get('tables', {}))} tables")
        check("pbkdf2" not in json.dumps(exported), "export: no password hash")

        page.goto(f"{ADMIN}{other_href}/delete")
        check("no recent export" in page.content(), "deletion: export required")
        check(page.locator("form[action$='/delete'] button[type=submit][disabled]").count() == 1, "deletion: button disabled without an export")
        shot(page, "delete-sans-export-1280")
        with page.expect_download():
            page.click(f"form[action='/players/{other_id}/export'] button[type=submit]")
        page.goto(f"{ADMIN}{other_href}/delete")
        check("export done" in page.content(), "deletion: export seen")
        shot(page, "delete-1280")
        axe(page, "delete")
        page.fill("#confirm", other_id)
        page.fill("#reason-deletion", "W4 browser test")
        page.click(f"form[action='/players/{other_id}/delete'] button[type=submit]")
        confirm(page)
        page.wait_for_url("**/players?ok=deleted")
        check("Player deleted." in page.content(), "deletion: message")
        resp = page.goto(f"{ADMIN}{other_href}")
        check(resp.status == 404, f"sheet of the deleted player: {resp.status}")
        state = ctx.storage_state()
        ctx.close()

        # 6. Tablet and mobile.
        for width, height, mobile in ((768, 1024, False), (375, 812, True)):
            c2 = context(width, height, mobile, state)
            p2 = c2.new_page()
            for name, path in (("list", "/players"), ("sheet-resume", first_href), ("sheet-currencies", f"{first_href}/currencies"),
                               ("sheet-items", f"{first_href}/items"), ("sheet-account", f"{first_href}/account")):
                p2.goto(ADMIN + path)
                no_horizontal_scroll(p2, f"{name} {width}")
                shot(p2, f"{name}-{width}")
            if width == 375:
                axe(p2, "sheet-account-375")
            c2.close()
        browser.close()
    return finish()


def finish():
    with open(os.path.join(OUT, f"{PREFIX}report.json"), "w") as f:
        json.dump(report, f, ensure_ascii=False, indent=2)
    print(f"{len(report['pages'])} screenshot(s), {len(failures)} failure(s)", flush=True)
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
