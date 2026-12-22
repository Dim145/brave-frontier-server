"""Browser test of batch W7 (summon gates), Playwright in a container.

Started by scripts/web-e2e.sh (BF_E2E_SCRIPT=docker/e2e/w7.py) in the pinned Playwright
image, on the Docker network of a fresh stack ("admin" account never logged in, empty
overlay) started with BF_WEB_RESTART=true. A local TCP relay presents the admin to the
browser as an SSH tunnel would (127.0.0.1:9091), as in docker/e2e/w3.py.

Flow (real test, admin in English):
  1. login of the initial account, forced change;
  2. the featured gate of the week (summonRotation.php): name, price, weight of the first
     unit doubled (live rates), title of the caption, rates text regenerated, dry-run
     validation (preview, effects), write: pending restart;
  3. rotation (draft: a week that changes), tiles, tickets, creation, import;
  4. key pages on tablet and mobile (no horizontal scrolling); axe-core;
  5. controlled restart; summonRotation.php (title) and summonUnits.php (price, chance of
     the unit = weight / total) take it into account; the page says "in service".

Variables: BF_E2E_HOST, BF_E2E_ADMIN_PASSWORD, BF_E2E_NEW_PASSWORD, BF_E2E_PREFIX (w7-),
BF_E2E_OUT (/out). Exit code 0 if everything passes.
"""
import json
import os
import re
import socket
import sys
import threading
import time
import urllib.request

from playwright.sync_api import sync_playwright

HOST = os.environ.get("BF_E2E_HOST", "bfserver")
GAME = f"http://{HOST}:8080"
ADMIN = "http://127.0.0.1:9091"
INITIAL = os.environ.get("BF_E2E_ADMIN_PASSWORD", "")
NEW_PASSWORD = os.environ.get("BF_E2E_NEW_PASSWORD", "Browser test of the W7 gates")
PREFIX = os.environ.get("BF_E2E_PREFIX", "w7-")
OUT = os.environ.get("BF_E2E_OUT", "/out")
AXE = "/vendor/axe.min.js"
NAME = "W7 test gate"
TITLE = "W7 test"

# The state of a file read at startup, before a restart: its pill and the page's banner.
PENDING = ("pending restart", "Pending restart.")

failures = []
report = {"pages": [], "axe": {}, "failures": failures, "notes": []}


def relay(local_port, target_host, target_port):
    srv = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    srv.bind(("127.0.0.1", local_port))
    srv.listen(32)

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
            try:
                upstream = socket.create_connection((target_host, target_port), timeout=5)
                upstream.settimeout(None)
            except OSError:
                client.close()
                continue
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
    page.wait_for_selector("dialog[open] #confirm-ok", timeout=5000)
    page.click("dialog[open] #confirm-ok")


def submit(page, selector):
    with page.expect_navigation():
        page.click(selector)


def wait_game(up, timeout=90):
    end = time.time() + timeout
    while time.time() < end:
        try:
            with urllib.request.urlopen(GAME + "/healthz", timeout=2) as r:
                ok = r.status == 200
        except Exception:
            ok = False
        if ok == up:
            return True
        time.sleep(0.5)
    return False


def game_json(path):
    with urllib.request.urlopen(GAME + path, timeout=10) as r:
        return json.loads(r.read().decode("utf-8"))


def main():
    os.makedirs(OUT, exist_ok=True)
    relay(9091, HOST, 9091)
    rot = game_json("/bf/gme/summonRotation.php")
    gate = rot["featured"][0]["gate"]
    note(f"featured gate of the week: {gate} \"{rot['featured'][0]['title']}\"")
    with sync_playwright() as pw:
        browser = pw.chromium.launch()

        def context(width, height, mobile=False, state=None):
            return browser.new_context(viewport={"width": width, "height": height}, device_scale_factor=2 if mobile else 1,
                                       is_mobile=mobile, has_touch=mobile, bypass_csp=True, locale="fr-FR",
                                       timezone_id="Europe/Paris", storage_state=state)

        # 1. Login, forced change.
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

        # 2. The list, then the featured gate.
        page.goto(ADMIN + "/gates")
        content = page.content()
        check("This week" in content and "Next week" in content and f"/gates/{gate}" in content, "list: rail and featured gate")
        shot(page, "gates-1280")
        axe(page, "gates")
        for query, name in [("tab=planned", "planned"), ("tab=off", "off"), ("tab=fix", "fix"), ("view=table", "table")]:
            page.goto(ADMIN + "/gates?" + query)
            check(page.locator(".gt-cards, #table-gates, .empty").count() > 0, f"list: {name}")
            shot(page, f"gates-{name}-1280")
            axe(page, f"gates {name}")
        page.goto(ADMIN + f"/gates/{gate}")
        shot(page, "gate-1280")
        axe(page, "gate")
        # The pool by intentions: the total follows the typing, the steps write nothing.
        share = page.locator("[data-share]").first
        typed = share.input_value()
        share.fill("0")
        check(page.locator(".gt-total-off").count() == 1, "guided pool: the total follows a share")
        share.fill(typed)
        submit(page, "#draws button[value=draw]")
        check(page.locator(".gt-draws li").count() == 10, "guided pool: ten summons")
        # The weights have their own page: live rates while typing, nothing written yet.
        page.goto(ADMIN + f"/gates/{gate}/weights")
        axe(page, "weights")
        weights = [int(v) for v in page.eval_on_selector_all("input[name=weight]", "els => els.map(e => e.value)")]
        units = page.eval_on_selector_all("input[name=unit]", "els => els.map(e => e.value)")
        check(len(weights) > 0, "editor: a pool")
        before = page.inner_text("tr[data-line] [data-chance]")
        page.fill("#weight-0", str(weights[0] * 2))
        page.wait_for_timeout(200)
        after = page.inner_text("tr[data-line] [data-chance]")
        check(before != after, f"live rates: {before} → {after}")
        shot(page, "gate-rates-direct-1280")
        submit(page, "#weights .savebar button[name=op][value=save]")
        check("done=saved" in page.url, "weights written")
        page.goto(ADMIN + f"/gates/{gate}")
        page.fill("#name", NAME)
        page.fill("#gems", "3")
        caption = page.input_value("#legend")
        new_caption = re.sub(r"(\[<color=[^>]*>)([^<]*)(</color>\])", lambda m: m.group(1) + TITLE + m.group(3), caption, count=1)
        title_changed = new_caption != caption
        if title_changed:
            page.fill("#legend", new_caption)
        submit(page, "#gate-form button[name=op][value=regenerate]")
        check("Rates" in page.input_value("#detail"), "rates text regenerated")
        submit(page, "#gate-form .savebar button[name=op][value=check]")
        content = page.content()
        check("The server would take this change" in content, "dry-run validation accepted")
        check("server/mst/gacha_mst.json" in content and "server/archive/gacha.json" in content, "preview: two files")
        shot(page, "gate-preview-1280")
        axe(page, "gate-preview")
        submit(page, "#gate-form .savebar button[name=op][value=save]")
        content = page.content()
        check("done=saved" in page.url and any(p in content for p in PENDING), "written, pending restart")
        shot(page, "gate-written-1280")

        # 3. Rotation, tiles, tickets, creation, import.
        page.goto(ADMIN + "/rotation")
        check(page.locator(".gt-board > li").count() == 8, "rotation: eight weeks")
        shot(page, "rotation-1280")
        axe(page, "rotation")
        page.goto(ADMIN + f"/rotation?gate={gate}")
        axe(page, "rotation gate")
        submit(page, "form:has(input[value=swap_gates]) button[type=submit]")
        check("Read this before you confirm" in page.content(), "rotation: change read back")
        shot(page, "rotation-plan-1280")
        axe(page, "rotation plan")
        page.goto(ADMIN + "/rotation/pool")
        axe(page, "rotation pool")
        submit(page, "button[name=op][value='down:0']")
        content = page.content()
        check("draft not written" in content and "was: " in content, "rotation: draft, weeks that change")
        shot(page, "rotation-draft-1280")
        for path, name in [("/gates/tiles", "tiles"), ("/gates/tickets?id=1", "tickets"), ("/gates/new", "new"),
                           ("/gates/import", "import")]:
            page.goto(ADMIN + path)
            check(page.title() != "" and "error" not in page.title().lower(), f"{name}: page served")
            shot(page, f"{name}-1280")
            axe(page, name)

        # 4. Tablet and mobile.
        state = ctx.storage_state()
        for label, (w, h, mobile) in {"768": (768, 1024, False), "375": (375, 812, True)}.items():
            small = context(w, h, mobile, state)
            p = small.new_page()
            for path, name in [("/gates", "gates"), (f"/gates/{gate}", "gate"), ("/rotation", "rotation"), ("/gates/tiles", "tiles"), ("/gates/tickets", "tickets")]:
                p.goto(ADMIN + path)
                no_horizontal_scroll(p, f"{name} {label}")
                shot(p, f"{name}-{label}")
            small.close()

        # 5. Controlled restart; the game pages take it into account.
        page.goto(ADMIN + "/restart")
        check("gacha_mst.json" in page.content(), "restart: pending files listed")
        page.click("form[action='/restart'] button[type=submit]")
        confirm(page)
        page.wait_for_selector("text=Restart requested", timeout=15000)
        check(wait_game(False, 30), "restart: the server stopped")
        check(wait_game(True, 120), "restart: the server came back")
        time.sleep(2)
        rot2 = game_json("/bf/gme/summonRotation.php")
        feat = next((g for g in rot2["featured"] if g["gate"] == gate), None)
        check(feat is not None, "summonRotation.php: the gate stays featured")
        if feat and title_changed:
            check(feat["title"] == TITLE, f"summonRotation.php: title {feat['title']!r}")
        su = game_json("/bf/gme/summonUnits.php")
        g2 = next((g for g in su["gates"] if g["gate"] == gate), None)
        check(g2 is not None and g2["gems"] == 3, f"summonUnits.php: price {g2 and g2['gems']}")
        new_weights = [weights[0] * 2] + weights[1:]
        total = sum(w for w in new_weights if w > 0)
        unit = int(units[0])
        expected = 100 * sum(w for u, w in zip(units, new_weights) if int(u) == unit) / total
        got = None
        for u in su["units"]:
            if u["id"] == unit:
                for g, pct in u["in"]:
                    if g == gate:
                        got = float(pct)
        check(got is not None and abs(got - expected) < 0.006, f"summonUnits.php: chance of {unit} {got}, expected {expected:.2f}")
        note(f"after the restart: title {feat and feat['title']!r}, price {g2 and g2['gems']}, chance {got} (expected {expected:.2f})")
        page.goto(ADMIN + f"/gates/{gate}")
        content = page.content()
        check("overlay, in service" in content and not any(p in content for p in PENDING), "page: in service")
        shot(page, "gate-after-restart-1280")
        browser.close()

    with open(os.path.join(OUT, f"{PREFIX}report.json"), "w") as f:
        json.dump(report, f, ensure_ascii=False, indent=1)
    print(f"{len(failures)} failure(s)", flush=True)
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
