"""Browser test of batch W9 (announcements and web content), Playwright in a container.

Started by scripts/web-e2e.sh (BF_E2E_SCRIPT=docker/e2e/w9.py) in the pinned Playwright
image, on the Docker network of a fresh stack ("admin" account never logged in, empty
overlay). A local TCP relay presents the admin to the browser as an SSH tunnel would
(127.0.0.1:9091), as in docker/e2e/w3.py.

Flow (real test, admin in English):
  1. login of the initial account, forced change;
  2. an announcement created in the admin: check (double preview in the phone frame: game
     page and data: page), publish;
  3. the game's News page served by the server (//bf/web/notice/indexCtrl.php, game port)
     shows it, at 320 x 464; no horizontal scrolling at 320 nor at 300 px;
  4. page and stylesheet of the design, game links (dry-run validation, write: pending
     restart), Links (limit W15), texts of the pages (preview, write; the French text of
     the terms page);
  5. key pages on tablet and mobile; axe-core.

Variables: BF_E2E_HOST, BF_E2E_ADMIN_PASSWORD, BF_E2E_NEW_PASSWORD, BF_E2E_PREFIX (w9-),
BF_E2E_OUT (/out). Exit code 0 if everything passes.
"""
import json
import os
import socket
import sys
import threading
import urllib.request

from playwright.sync_api import sync_playwright

HOST = os.environ.get("BF_E2E_HOST", "bfserver")
GAME = f"http://{HOST}:8080"
ADMIN = "http://127.0.0.1:9091"
INITIAL = os.environ.get("BF_E2E_ADMIN_PASSWORD", "")
NEW_PASSWORD = os.environ.get("BF_E2E_NEW_PASSWORD", "Browser test of the W9 announcements")
PREFIX = os.environ.get("BF_E2E_PREFIX", "w9-")
OUT = os.environ.get("BF_E2E_OUT", "/out")
AXE = "/vendor/axe.min.js"
TITLE = "Maintenance W9"
BODY = ("The server stops on **Monday** for 30 minutes.\n\n"
        "- Gates and events stay as they are\n- Gifts arrive after the restart\n\n"
        "Questions? [Join the Discord](https://discord.gg/example)")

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


def game_text(path):
    with urllib.request.urlopen(GAME + path, timeout=10) as r:
        return r.status, r.read().decode("utf-8")


def main():
    os.makedirs(OUT, exist_ok=True)
    relay(9091, HOST, 9091)
    status, before = game_text("//bf/web/notice/indexCtrl.php?os=2")
    check(status == 200 and TITLE not in before, "News page before: served, without the announcement")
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

        # 2. An announcement: check (double preview), publish.
        page.goto(ADMIN + "/news")
        check("Nothing announced yet" in page.content(), "empty list at the start")
        shot(page, "news-empty-1280")
        axe(page, "news")
        page.goto(ADMIN + "/news/announce")
        page.fill("#title", TITLE)
        page.fill("#body", BODY)
        submit(page, ".savebar .btn-gold")
        check(page.url.endswith("/where"), f"announce: {page.url}")
        frame = page.frame_locator("#preview-game")
        check(TITLE in frame.locator("body").inner_text(timeout=10000), "preview: game page")
        axe(page, "announce-where")
        submit(page, ".savebar .btn-gold")
        axe(page, "announce-when")
        submit(page, ".savebar .btn-gold")
        content = page.content()
        check("will be published at once" in content and "checklist" in content, "check: sentence and checks")
        page.wait_for_timeout(300)
        shot(page, "post-preview-1280")
        axe(page, "announce-check")
        submit(page, ".savebar .btn-gold")
        check("is online in the game" in page.content() and "And now?" in page.content(), "publish: what follows")
        page.goto(ADMIN + "/news")
        check("state-live" in page.content() and TITLE in page.content(), "list: online")
        shot(page, "news-1280")

        # 3. The game's News page, served by the server, at 320 x 464.
        status, html = game_text("//bf/web/notice/indexCtrl.php?friendId=123456789&os=2")
        check(status == 200 and TITLE in html and "<strong>Monday</strong>" in html, "News page served: the announcement, rendered")
        check(html.count(TITLE) == 1, "News page: the title only once")
        phone = context(320, 464, mobile=True)
        gp = phone.new_page()
        gp.goto(GAME + "//bf/web/notice/indexCtrl.php?friendId=123456789&os=2")
        check(TITLE in gp.inner_text("body"), "News page at 320 x 464: the announcement")
        no_horizontal_scroll(gp, "News page 320")
        shot(gp, "game-news-320", full=False)
        shot(gp, "game-news-320-full")
        axe(gp, "game-news")
        gp.set_viewport_size({"width": 300, "height": 464})
        no_horizontal_scroll(gp, "News page 300")
        phone.close()

        # 4. Page and stylesheet, links, Links, texts.
        page.goto(ADMIN + "/news/page")
        page.click("form.panel details > summary")
        submit(page, "button[value=design]:not(.visually-hidden)")
        check("background:#" in page.input_value("#css"), "stylesheet of the design filled in")
        submit(page, ".savebar button[value=save]")
        check("News page saved" in page.content(), "page saved")
        page.goto(ADMIN + "/news")
        shot(page, "news-apercus-1280")

        page.goto(ADMIN + "/links")
        shot(page, "links-1280")
        axe(page, "links")
        page.fill("#url_contact_url", "https://bf.example.org/bf/web/contact")
        submit(page, "form[action='/links/game'] .savebar button[value=check]")
        check("one launch later" in page.content(), "links: effects")
        shot(page, "links-checked-1280")
        submit(page, "form[action='/links/game'] .savebar button[value=save]")
        check("Addresses saved" in page.content() and "Pending restart." in page.content(), "links: written, pending")

        page.goto(ADMIN + "/pages")
        shot(page, "texts-1280")
        axe(page, "texts")
        page.goto(ADMIN + "/pages/page.terms?lang=fr")
        # The French text of the terms page: player-facing content in French, as written.
        page.fill("#body", "**Jouez loyalement.** Pas de triche.")
        submit(page, ".savebar button[value=preview]")
        check("<strong>Jouez loyalement.</strong>" in page.content(), "text: preview")
        shot(page, "text-preview-1280")
        submit(page, ".savebar button[value=save]")
        check("Text saved" in page.content(), "text: saved")

        # 5. Tablet and mobile.
        state = ctx.storage_state()
        for (w, h, mobile, label) in [(768, 1024, False, "768"), (375, 812, True, "375")]:
            small = context(w, h, mobile, state)
            p = small.new_page()
            for path, name in [("/news", "news"), ("/news/1", "post"), ("/links", "links"), ("/pages", "texts")]:
                p.goto(ADMIN + path)
                no_horizontal_scroll(p, f"{name} {label}")
                shot(p, f"{name}-{label}")
            small.close()
        browser.close()

    with open(os.path.join(OUT, f"{PREFIX}report.json"), "w") as f:
        json.dump(report, f, ensure_ascii=False, indent=1)
    print(f"{len(failures)} failure(s)", flush=True)
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
