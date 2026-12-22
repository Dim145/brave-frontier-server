"""Browser test of batch W8 (events and login calendar), Playwright in a container.

Run by scripts/web-e2e.sh (BF_E2E_SCRIPT=docker/e2e/w8.py) in the pinned Playwright
image, on the Docker network of a fresh stack ("admin" account never logged in, empty
overlay) started with BF_WEB_RESTART=true. A local TCP relay presents the admin to the
browser as an SSH tunnel (127.0.0.1:9091), like docker/e2e/w7.py.

Flow (real test):
  1. login with the initial account, forced change;
  2. event rotation: the event that follows this week's is removed from the
     pool, "Keep this week" realigns the first week, the
     weeks that change are shown, dry-run validation, write: "pending
     restart";
  3. editor of an event, new event; Bazaar: the price of the first offer changed,
     validated as a dry run, written; login calendar: a day added, written; window and
     icons; pages of a player;
  4. key pages at 1280, 768 and 375 px: no horizontal scrolling, heights measured
     (Bazaar, calendar and editor of an event under 4,000 px at 375 px, thanks to the folds);
     axe-core, on mobile too on these three pages;
  5. controlled restart; eventRotation.php: same event this week, new
     event next week; forgeStatus.php: the three files applied.

Variables: BF_E2E_HOST, BF_E2E_ADMIN_PASSWORD, BF_E2E_NEW_PASSWORD, BF_E2E_PREFIX (w8-),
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
NEW_PASSWORD = os.environ.get("BF_E2E_NEW_PASSWORD", "Browser test of the W8 events")
PREFIX = os.environ.get("BF_E2E_PREFIX", "w8-")
OUT = os.environ.get("BF_E2E_OUT", "/out")
AXE = "/vendor/axe.min.js"

failures = []
report = {"pages": [], "axe": {}, "heights": {}, "failures": failures, "notes": []}
PHONE_MAX = 4000  # target height at 375 px for the pages with folds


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


def height(page, label):
    h = page.evaluate("document.documentElement.scrollHeight")
    report["heights"][label] = h
    print(f"height {label}: {h} px", flush=True)
    return h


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


def shown(page):
    """The text of the page (not its HTML: quotes and apostrophes unescaped; not its rendering:
    no CSS text-transform)."""
    return page.text_content("body")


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
    before = game_json("/bf/gme/eventRotation.php")
    current = before.get("event", {}).get("name")
    note(f"before: this week \"{current}\", the next \"{before.get('next_event', {}).get('name')}\"")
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

        # 2. The rotation: remove the event that follows this week's, keep this week's.
        page.goto(ADMIN + "/events")
        content = shown(page)
        check("Event of the week" in content and "Is it ready?" in content and current and current in content, "folder of the event of the week")
        shot(page, "events-folder-1280")
        axe(page, "events-folder")
        page.goto(ADMIN + "/events?rotation=1")
        check("Keep this week" in shown(page), "rotation: unfolded")
        shot(page, "events-1280")
        axe(page, "events")
        names = page.eval_on_selector_all("ol.ordered > li a", "els => els.map(e => e.textContent.trim())")
        check(len(names) >= 3 and current in names, f"pool: {names}")
        i = names.index(current)
        removed = names[(i + 1) % len(names)]
        expected_next = names[(i + 2) % len(names)]
        submit(page, f"button[name=op][value='remove:{(i + 1) % len(names)}']")
        submit(page, "button[name=op][value=realign]")
        content = shown(page)
        check("unwritten draft" in content and "was: " in content, "rotation: draft, weeks that change")
        shot(page, "events-draft-1280")
        submit(page, ".form-actions button[name=op][value=check]")
        content = shown(page)
        check("The server would take this change" in content and "Week of Monday" in content and "removed from the pool" in content,
              "rotation: dry-run validation, effects")
        shot(page, "events-preview-1280")
        axe(page, "events-preview")
        submit(page, ".form-actions button[name=op][value=save]")
        content = shown(page)
        check("done=saved" in page.url and "pending restart" in content, "rotation written, pending restart")
        shot(page, "events-written-1280")

        # 3. Editor of an event, new event, Bazaar, calendar, window and icons, player.
        page.goto(ADMIN + "/events/swap")
        check("See the exchange" in shown(page), "swap: the two weeks are asked for")
        axe(page, "events-swap")
        page.goto(ADMIN + "/events/event/0")
        check("Paying missions" in shown(page), "editor of an event")
        shot(page, "event-1280")
        axe(page, "event")
        page.goto(ADMIN + "/events/event/new")
        page.fill("#name", "Essai W8")
        submit(page, ".savebar button[name=op][value=check]")
        check("Choose a token" in shown(page), "new event: form error tied to the field")
        shot(page, "event-new-error-1280")
        axe(page, "event-new")

        page.goto(ADMIN + "/events/bazaar")
        shot(page, "bazar-1280")
        axe(page, "bazaar")
        # The offers of a token are in a fold: opened by a click, without any particular script.
        folds = page.locator("form[aria-label='Offers of the permanent Bazaar'] details:not([open]) > summary")
        check(folds.count() > 0, "Bazaar: offers folded by token")
        folds.first.click()
        page.click("details[open] table a.btn")
        page.wait_for_url("**/events/bazaar?offer=*")
        price = int(page.input_value("#o_price"))
        offer = page.input_value("#o_id")
        page.fill("#o_price", str(price + 5))
        submit(page, "#offer .savebar button[name=op][value=check]")
        check("The server would take this change" in shown(page), "Bazaar: dry-run validation")
        shot(page, "bazar-preview-1280")
        submit(page, "#offer .savebar button[name=op][value=save]")
        content = shown(page)
        check("done=saved" in page.url and "replaced" in content, "Bazaar: offer replaced, written")
        check(page.locator("details[open] table").count() == 1, "Bazaar: the fold of the written offer stays open")
        shot(page, "bazar-written-1280")

        page.goto(ADMIN + "/login-calendar")
        shot(page, "login-1280")
        axe(page, "login")
        days = int(page.input_value("input[name=days]"))
        submit(page, "#day-add")
        check(f"Day {days + 1}" in shown(page), "calendar: a day added to the draft")
        check(page.locator(f".ev-compose h2#day-{days + 1}").count() == 1 and page.locator(".ev-cell").count() == days + 1,
              "calendar: the added day is open in the composer")
        submit(page, "button[name=op][value='add:gem']")
        submit(page, ".savebar button[name=op][value=check]")
        check("The server would take this change" in shown(page) and f"{days} → {days + 1}" in shown(page), "calendar: dry-run validation")
        shot(page, "login-preview-1280")
        submit(page, ".savebar button[name=op][value=save]")
        check("done=saved" in page.url, "calendar written")
        page.goto(ADMIN + "/login-calendar/campaign")
        check("The picture of each day" in shown(page), "window and icons")
        shot(page, "campaign-1280")
        axe(page, "campaign")
        for path, name in [("/login-calendar/player", "case-player"), ("/events/player?q=unknown", "purchases-player")]:
            page.goto(ADMIN + path)
            shot(page, f"{name}-1280")
            axe(page, name)

        # 4. Desktop, tablet and mobile: horizontal scrolling, heights; axe on mobile on
        # the pages with folds.
        state = ctx.storage_state()
        folded = ("event", "bazaar", "login")
        for label, (w, h, mobile) in {"1280": (1280, 900, False), "768": (768, 1024, False), "375": (375, 812, True)}.items():
            small = context(w, h, mobile, state)
            p = small.new_page()
            for path, name in [("/events", "events"), ("/events/event/0", "event"), ("/events/bazaar", "bazaar"),
                               ("/login-calendar", "login"), ("/login-calendar/campaign", "campaign"), ("/login-calendar/player", "case-player")]:
                p.goto(ADMIN + path)
                no_horizontal_scroll(p, f"{name} {label}")
                tall = height(p, f"{name}-{label}")
                if label == "375" and name in folded:
                    check(tall <= PHONE_MAX, f"{name} at 375 px: {tall} px high (target: {PHONE_MAX} at most)")
                    axe(p, f"{name}-375")
                if label != "1280":
                    shot(p, f"{name}-{label}")
            # An open fold does not scroll the page sideways: the longest of each page.
            if label == "375":
                for path, name in [("/events/event/0", "event"), ("/events/bazaar?expand=1", "bazaar"),
                                   ("/login-calendar?expand=1", "login")]:
                    p.goto(ADMIN + path)
                    p.evaluate("document.querySelectorAll('main details').forEach(d => { d.open = true; })")
                    no_horizontal_scroll(p, f"{name} unfolded 375")
                    height(p, f"{name}-expanded-375")
            small.close()

        # 5. Controlled restart; eventRotation.php and forgeStatus.php take it into account.
        page.goto(ADMIN + "/restart")
        check("event_rotation.json" in page.content(), "restart: pending files listed")
        page.click("form[action='/restart'] button[type=submit]")
        confirm(page)
        page.wait_for_selector("text=Restart requested", timeout=15000)
        check(wait_game(False, 30), "restart: the server stopped")
        check(wait_game(True, 120), "restart: the server came back")
        time.sleep(2)
        after = game_json("/bf/gme/eventRotation.php")
        got, got_next = after.get("event", {}).get("name"), after.get("next_event", {}).get("name")
        check(got == current, f"eventRotation.php: this week \"{got}\", expected \"{current}\"")
        check(got_next == expected_next and got_next != removed, f"eventRotation.php: next week \"{got_next}\", expected \"{expected_next}\"")
        note(f"after restart: this week \"{got}\", the next \"{got_next}\" (\"{removed}\" removed from the pool)")
        status = game_json("/bf/gme/forgeStatus.php")
        applied = {name: a.get("applied") for name, a in status.get("archive", {}).items()}
        note(f"forgeStatus.php: {applied}")
        for name in ("event_rotation.json", "event_exchange.json", "login_campaign.json"):
            check(applied.get(name) is True, f"forgeStatus.php: {name} applied")
        page.goto(ADMIN + "/events?rotation=1")
        content = shown(page)
        check("pending restart" not in content and expected_next in content, "rotation: in service after restart")
        shot(page, "events-after-restart-1280")
        page.goto(ADMIN + "/events/bazaar")
        check("pending restart" not in shown(page) and offer in page.content(), "Bazaar: in service after restart")
        browser.close()

    with open(os.path.join(OUT, f"{PREFIX}report.json"), "w") as f:
        json.dump(report, f, ensure_ascii=False, indent=1)
    print(f"{len(failures)} failure(s)", flush=True)
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
