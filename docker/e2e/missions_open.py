"""Browser test of the guided journey "Open or close something" (missions), Playwright in a container.

Run by scripts/web-e2e.sh (BF_E2E_SCRIPT=docker/e2e/missions_open.py) in the pinned Playwright
image, on the Docker network of a fresh stack ("admin" account never logged in, empty overlay),
like docker/e2e/w6.py.

Flow, without a single id typed:
  1. login with the initial account, forced change;
  2. tree: the first area of land 1, its first dungeon; "Open or close" enters the wizard with it;
  3. when, and after, check, write: nothing is written before the last button; the game port
     (forgeStatus.php) shows the rule; the receipt links to the announcement, prefilled;
  4. the rules page says it in one sentence; its tabs; "Edit" comes back with the hours filled in,
     and changing them replaces the rule instead of adding one;
  5. "Same hours for another" keeps the hours and asks what;
  6. "Remove" asks first and says what changes; the rule goes, "Undo" puts it back;
  7. the mission page: open or closed and why, the rule, who finished it;
  8. the same pages at 1024, 768 and 375 px (no horizontal scrolling), axe-core.
"""
import json
import os
import re
import socket
import sys
import threading
import urllib.request

from playwright.sync_api import sync_playwright

HOST = os.environ.get("BF_E2E_HOST", "bfserver")
GAME = f"http://{HOST}:8080"
ADMIN = "http://127.0.0.1:9091"
INITIAL = os.environ.get("BF_E2E_ADMIN_PASSWORD", "")
NEW_PASSWORD = os.environ.get("BF_E2E_NEW_PASSWORD", "Browser test of the opening wizard")
PREFIX = os.environ.get("BF_E2E_PREFIX", "missions-open-")
OUT = os.environ.get("BF_E2E_OUT", "/out")
AXE = "/vendor/axe.min.js"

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


def submit(page, selector):
    with page.expect_navigation():
        page.click(selector)


def shown(page):
    """The text of the page (not its HTML: apostrophes and quotes unescaped; not its rendering:
    no CSS text-transform)."""
    return page.text_content("body")


def rules_status(page):
    """The rules as the game port has them. An admin page is asked for first: it makes the server
    read a changed file again (at most every 2 s)."""
    page.wait_for_timeout(2200)
    page.request.get(ADMIN + "/missions/rules")
    with urllib.request.urlopen(GAME + "/bf/gme/forgeStatus.php", timeout=10) as r:
        return json.loads(r.read().decode("utf-8"))["rules"]


def windows(page):
    """The ids of the windows of the rules page, from the rule as written."""
    page.goto(ADMIN + "/missions/rules")
    return [json.loads(t)["id"] for t in page.locator(".ru-raw").all_text_contents()]


def when(page, start, end):
    """Step 2: every evening, from start to end."""
    page.check("input[name=model][value=evening]")
    page.fill("#oc-from", start)
    page.fill("#oc-to", end)


def onward(page):
    """From step 2 to the check, whether or not "And after?" is asked."""
    submit(page, "main .savebar button.btn-gold")
    if "/missions/open/after" in page.url:
        submit(page, "main .savebar button.btn-gold")
    check("/missions/open/check" in page.url, f"wizard: the check ({page.url})")


def main():
    os.makedirs(OUT, exist_ok=True)
    relay(9091, HOST, 9091)
    with sync_playwright() as pw:
        browser = pw.chromium.launch()

        def context(width, height, state=None):
            return browser.new_context(viewport={"width": width, "height": height}, bypass_csp=True, locale="fr-FR",
                                       timezone_id="Europe/Paris", storage_state=state)

        # 1. Login, forced change.
        ctx = context(1440, 900)
        page = ctx.new_page()
        page.goto(ADMIN + "/login")
        page.fill("#login", "admin")
        page.fill("#password", INITIAL)
        submit(page, "button[type=submit]")
        page.wait_for_url("**/password")
        page.fill("#new", NEW_PASSWORD)
        page.fill("#confirm", NEW_PASSWORD)
        page.click("form[action='/password'] button[type=submit]")
        page.wait_for_url("**/?ok=password")

        # 2. From the tree to the wizard.
        page.goto(ADMIN + "/missions?land=1")
        zone = page.get_attribute("#zones .ms-card a", "href")
        page.goto(ADMIN + zone)
        name = page.locator(".ms-dungeon h3").first.inner_text()
        mission = page.locator(".ms-dungeon .ms-rows a.ms-name").first.get_attribute("href")
        enter = page.locator(".ms-dungeon-head a[href^='/missions/open/when?what=dungeon-']").first.get_attribute("href")
        what = re.search(r"dungeon-\d+", enter).group(0)
        check(rules_status(page)["present"] is False, "no rule at the start")
        page.goto(ADMIN + enter)
        check(name in shown(page), "wizard: the dungeon is chosen already")

        # 3. When, after, check, write.
        when(page, "18:00", "22:00")
        shot(page, "when-1440")
        axe(page, "when")
        onward(page)
        content = shown(page)
        check(name in content and "18:00" in content and "22:00" in content, "check: the sentence read back")
        check(rules_status(page)["present"] is False, "check: nothing is written yet")
        shot(page, "check-1440")
        axe(page, "check")
        submit(page, "main .savebar button.btn-gold")
        check("/missions/open/done" in page.url, f"written ({page.url})")
        st = rules_status(page)
        check(st["present"] and st["counts"]["schedules"] == 1 and not st["error"], f"game port: the rule ({st})")
        announce = page.get_attribute("a[href*='/news/announce?'][href*='body=']", "href")
        check(bool(announce), "receipt: link to the announcement, prefilled")
        check(page.locator("form[action='/missions/rules/undo']").count() == 1, "receipt: undo")
        shot(page, "done-1440")
        axe(page, "done")
        if announce:
            page.goto(ADMIN + announce)
            check(name in page.content(), "announcement: the text names the dungeon")

        # 4. The rules page, its tabs, Edit.
        check(windows(page) == [what], "rules: one rule, named after its dungeon")
        text = page.locator(".ru-text").first.inner_text()
        check(name in text and "from 18:00 to 22:00" in text, f"rules: the sentence ({text!r})")
        shot(page, "rules-1440")
        axe(page, "rules")
        page.goto(ADMIN + "/missions/rules?tab=ended")
        check("No rule here" in shown(page), "rules: the tab of the ended ones is empty")
        page.goto(ADMIN + "/missions/rules")
        with page.expect_navigation():
            page.click(".ru-actions a[href*='edit=']")
        check(page.input_value("#oc-from") == "18:00" and page.is_checked("input[name=model][value=evening]"),
              "edit: the hours are filled in")
        when(page, "19:00", "23:00")
        onward(page)
        submit(page, "main .savebar button.btn-gold")
        check(windows(page) == [what], "edit: the rule is replaced, not added")
        check("from 19:00 to 23:00" in page.locator(".ru-text").first.inner_text(), "edit: the new hours")

        # 5. Same hours for another.
        copy = page.get_attribute(".ru-actions a[href^='/missions/open?']", "href")
        check(bool(copy) and "what=" not in copy and "19%3A00" in copy, f"duplicate: the hours without the dungeon ({copy})")

        # 6. Remove, undo.
        before = rules_status(page)["sha256"]
        page.goto(ADMIN + "/missions/rules")
        with page.expect_navigation():
            page.click(".ru-actions a[href^='/missions/rules/remove']")
        check("What changes at once" in shown(page) and name in shown(page), "removal: what it changes")
        check(rules_status(page)["present"], "removal: nothing is written before the button")
        shot(page, "remove-1440")
        axe(page, "remove")
        submit(page, "main .savebar button.btn-danger")
        check("done=removed" in page.url and "No rule yet" in shown(page), f"removed ({page.url})")
        check(rules_status(page)["present"] is False, "game port: the rule is gone")
        shot(page, "removed-1440")
        submit(page, "form[action='/missions/rules/undo'] button")
        check("done=undone" in page.url, f"undone ({page.url})")
        check(rules_status(page)["sha256"] == before, "undo: the same rules as before")

        # 7. The mission page.
        page.goto(ADMIN + mission)
        content = shown(page)
        check("Who finished it" in content and "Nobody has finished it yet." in content, "mission: who finished it")
        check("from 19:00 to 23:00" in content, "mission: the rule of its dungeon, in words")
        shot(page, "mission-1440")
        axe(page, "mission")

        # 8. Narrower.
        state = ctx.storage_state()
        for width, height in ((1024, 900), (768, 1024), (375, 812)):
            c2 = context(width, height, state)
            p2 = c2.new_page()
            for label, path in (("rules", "/missions/rules"), ("remove", f"/missions/rules/remove?kind=window&id={what}"),
                                ("tree", "/missions"), ("land", "/missions?land=1"), ("area", zone), ("mission", mission),
                                ("search", "/missions?q=" + name.split()[0]), ("when", enter)):
                p2.goto(ADMIN + path)
                no_horizontal_scroll(p2, f"{label} at {width} px")
                shot(p2, f"{label}-{width}")
                if width == 375:
                    axe(p2, f"{label} (phone)")
            c2.close()
        browser.close()
    return finish()


def finish(name="report"):
    with open(os.path.join(OUT, f"{PREFIX}{name}.json"), "w") as f:
        json.dump(report, f, ensure_ascii=False, indent=1)
    print(f"{len(failures)} failure(s)", flush=True)
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
