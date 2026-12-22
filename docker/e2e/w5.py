"""Browser test of batch W5 (players' units), Playwright in a container.

Started by scripts/web-e2e.sh (BF_E2E_SCRIPT=docker/e2e/w5.py) in the pinned Playwright image,
on the Docker network of a stack whose admin has never been used (initial "admin" account)
and whose database holds players with units (for example the one left by the bfdiff
regression). As in docker/e2e/w4.py, a local TCP relay presents the admin to the browser as
an SSH tunnel would (127.0.0.1:9091).

Flow (admin in English):
  1. login of the initial account, forced change;
  2. the first player of the list: Units tab (thumbnails, states, filters);
  3. direct gift of a unit (picker, level 10), then its page: change (BB at the maximum, HP
     imps at the cap, lock), out-of-bounds rejection shown and without effect;
  4. gift through the Presents box (two units, one per gift); "locked" filter;
  5. deletion of the given unit (typed confirmation, dialog); the leader of the active squad
     has no deletion form;
  6. tablet and mobile (no horizontal scrolling); axe-core.

Variables: BF_E2E_HOST, BF_E2E_ADMIN_PASSWORD, BF_E2E_NEW_PASSWORD, BF_E2E_PREFIX (w5-),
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
NEW_PASSWORD = os.environ.get("BF_E2E_NEW_PASSWORD", "Browser test of the W5 units")
PREFIX = os.environ.get("BF_E2E_PREFIX", "w5-")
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


def confirm(page):
    """The confirmation dialog of the script (data-confirm): "ok"."""
    page.wait_for_selector("dialog[open] #confirm-ok")
    page.click("dialog[open] #confirm-ok")


def pick_unit(page, query, fallback):
    """The unit picker (data-picker): the first suggestion, otherwise the typed id."""
    page.evaluate("document.getElementById('unit-settings').open = true")  # folded at the bottom of the tab
    picker = page.locator("#pl-unit")
    picker.fill("")
    picker.type(query, delay=40)
    try:
        page.wait_for_function("document.querySelectorAll('#pl-unit-list [role=option]').length > 0", timeout=5000)
        picker.press("ArrowDown")
        picker.press("Enter")
        chosen = page.evaluate("document.querySelector('#pl-unit + input').value")
    except Exception:  # noqa: BLE001 - catalog without this unit
        chosen = ""
    if not chosen:
        picker.fill(fallback)
    return chosen or fallback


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

        # 1. Login.
        ctx = context(1280, 900)
        page = ctx.new_page()
        page.goto(ADMIN + "/login")
        page.fill("#login", "admin")
        page.fill("#password", INITIAL)
        page.click("button[type=submit]")
        page.wait_for_load_state()
        if "/password" in page.url:
            page.fill("#new", NEW_PASSWORD)
            page.fill("#confirm", NEW_PASSWORD)
            page.click("form[action='/password'] button[type=submit]")
            page.wait_for_url("**/?ok=password")
        else:  # stack already used by an earlier test: the changed password
            note("admin account already initialised: login with the new password")
            page.goto(ADMIN + "/login")
            page.fill("#login", "admin")
            page.fill("#password", NEW_PASSWORD)
            page.click("button[type=submit]")
            page.wait_for_load_state()

        # 2. The first player: Units tab.
        page.goto(ADMIN + "/players")
        href = page.locator("table tbody tr th a").first.get_attribute("href")
        pid = href.rsplit("/", 1)[-1]
        base = ADMIN + href
        page.goto(base + "/units")
        rows = page.locator("#pl-units > li").count()
        note(f"player {pid}: {rows} unit(s), {page.locator('#pl-units img').count()} thumbnail(s)")
        check(rows >= 1, "Units tab: at least one unit")
        check(page.locator(f"form[action='/players/{pid}/units/give']").count() == 1, "Units tab: gift form")
        shot(page, "units-1280")
        axe(page, "units")

        # 3. Direct gift, level 10: the unit's page.
        chosen = pick_unit(page, "vargas", "10011")
        note(f"unit chosen: {chosen}")
        page.check("input[name=mode][value=direct]")
        page.fill("#pl-unit-level", "10")
        page.fill("#reason-unit", "W5 browser test")
        page.click(f"form[action='/players/{pid}/units/give'] button[type=submit]")
        page.wait_for_url(re.compile(r".*/units/\d+\?ok=unit-given(&entry=\d+)?$"))
        uid = page.url.split("/units/", 1)[1].split("?", 1)[0]
        unit_url = f"{base}/units/{uid}"
        check("Unit(s) added directly" in page.content(), "direct gift: message")
        check(page.input_value("#u-level") == "10", f"direct gift: level {page.input_value('#u-level')}")
        note(f"unit given: instance {uid}")
        shot(page, "unit-donnee-1280")
        axe(page, "unit")

        # Change: BB at the maximum, HP imps at the cap, lock.
        bb_max = page.get_attribute("#u-bb", "max") or ""
        if page.locator("#u-bb:not([disabled])").count() and bb_max not in ("", "0"):
            page.fill("#u-bb", bb_max)
        imp_max = page.get_attribute("#u-imp_hp", "max") or "0"
        page.fill("#u-imp_hp", imp_max)
        page.check("input[name=locked]")
        page.fill("#reason-edit", "W5 browser test")
        page.click(f"form[action='/players/{pid}/units/{uid}/edit'] button[type=submit]")
        page.wait_for_url(re.compile(r".*\?ok=unit-modified(&entry=\d+)?$"))
        check("Unit changed." in page.content(), "change: message")
        check(page.input_value("#u-imp_hp") == imp_max, "change: HP imps at the cap")
        check(page.is_checked("input[name=locked]"), "change: lock set")
        note(f"BB {bb_max or '—'}, imps HP {imp_max}")
        shot(page, "unit-modified-1280")

        # Out-of-bounds rejection: shown next to the form, without effect.
        page.evaluate("document.getElementById('u-level').removeAttribute('max')")
        page.fill("#u-level", "9999")
        page.click(f"form[action='/players/{pid}/units/{uid}/edit'] button[type=submit]")
        page.wait_for_load_state()
        check("level: from 1 to" in page.content(), "out-of-bounds rejection shown")
        shot(page, "unit-rejected-1280")
        page.goto(unit_url)
        check(page.input_value("#u-level") == "10", "the rejection wrote nothing")

        # 4. Gift through the Presents box; "locked" filter.
        page.goto(base + "/units")
        pick_unit(page, "vargas", "10011")
        page.fill("#pl-unit-count", "2")
        page.fill("#pl-unit-text", "W5 test")
        page.click(f"form[action='/players/{pid}/units/give'] button[type=submit]")
        page.wait_for_url("**/units?ok=unit-gift*")
        check("Presents box" in page.content(), "gift through presents: message")
        page.goto(base + "/gifts")
        check(page.content().count("W5 test") >= 2, "gift through presents: two gifts in the box")
        page.goto(base + "/units?state=locked")
        check(page.locator(f"a[href='/players/{pid}/units/{uid}']").count() == 1, "\"locked\" filter")
        shot(page, "units-filter-1280")

        # 5. Deletion of the given unit (locked: typed confirmation).
        page.goto(unit_url)
        page.fill("#u-confirmation", uid)
        page.fill("#reason-delete", "W5 browser test")
        shot(page, "unit-suppression-1280")
        axe(page, "unit-modifiable")
        page.click(f"form[action='/players/{pid}/units/{uid}/delete'] button[type=submit]")
        confirm(page)
        page.wait_for_url(re.compile(r".*/units\?ok=unit-deleted(-session)?(&entry=\d+)?$"))
        check("Unit deleted;" in page.content(), "deletion: message")
        shot(page, "units-deleted-1280")
        resp = page.goto(unit_url)
        check(resp.status == 404, f"deleted unit: {resp.status}")

        # The leader of the active squad: no deletion form.
        page.goto(base + "/units?state=leader")
        leader = page.locator("#pl-units li:has-text(\"friends' helper\") a")
        leader_url = ""
        if check(leader.count() >= 1, "the leader of the active squad is marked"):
            leader_url = ADMIN + leader.first.get_attribute("href")
            page.goto(leader_url)
            check("The player first changes the leader in the game." in page.content(), "leader: deletion explained")
            check(page.locator("form[action$='/delete']").count() == 0, "leader: no deletion form")
            shot(page, "unit-chef-1280")
        state = ctx.storage_state()
        ctx.close()

        # 6. Tablet and mobile.
        for width, height, mobile in ((768, 1024, False), (375, 812, True)):
            c2 = context(width, height, mobile, state)
            p2 = c2.new_page()
            pages = [("units", base + "/units")]
            if leader_url:
                pages.append(("unit-chef", leader_url))
            for name, url in pages:
                p2.goto(url)
                no_horizontal_scroll(p2, f"{name} {width}")
                shot(p2, f"{name}-{width}")
            if width == 375:
                axe(p2, "unit-375")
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
