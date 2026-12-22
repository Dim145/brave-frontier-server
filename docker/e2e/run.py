"""Browser test of the web interface (batch W1, docs/web.md), Playwright in a container.

Started by scripts/web-e2e.sh in the pinned Playwright image, on the Docker network of the
stack. The admin accepts HTTP only on the loopback: a local TCP relay
(127.0.0.1:9091 -> <host>:9091) presents it to the browser as an SSH tunnel would.

Flow:
  1. public site (home, status) at 375, 768 and 1280 px, in English and in French;
  2. in-game pages at 320 x 464 (notices, credits, terms);
  3. admin (in English, the default language): login of the initial admin account, forced
     change, dashboard, creation of a second owner account, audit log, component gallery,
     mobile menu, sign-out; at 375, 768 and 1280 px;
     the home page: "To do" next to "Now in the game", the task cards, the four weeks; its
     "Server details" (batch W14): figures, "This week", the overlay file by file (a file
     written by the admin shows there as pending restart, and in "To do"), token API,
     latest actions; a viewer does not see the log there, and switches the admin to French;
  4. axe-core (if /vendor/axe.min.js is mounted) on the key pages: serious or critical
     violations counted.

Variables: BF_E2E_HOST (bfserver), BF_E2E_ADMIN_PASSWORD (initial password of the admin
account, fresh stack), BF_E2E_NEW_PASSWORD, BF_E2E_PREFIX (w1-), BF_E2E_OUT (/out).
Exit code: 0 if the whole flow passes and no serious violation is seen.
"""
import json
import os
import re
import socket
import sys
import threading

from playwright.sync_api import sync_playwright

HOST = os.environ.get("BF_E2E_HOST", "bfserver")
GAME = f"http://{HOST}:8080"
ADMIN = "http://127.0.0.1:9091"
INITIAL = os.environ.get("BF_E2E_ADMIN_PASSWORD", "")
NEW_PASSWORD = os.environ.get("BF_E2E_NEW_PASSWORD", "Browser test of the W1 grimoire")
PREFIX = os.environ.get("BF_E2E_PREFIX", "w1-")
OUT = os.environ.get("BF_E2E_OUT", "/out")
AXE = "/vendor/axe.min.js"

failures = []
report = {"pages": [], "axe": {}, "failures": failures}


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


def main():
    os.makedirs(OUT, exist_ok=True)
    relay(9091, HOST, 9091)
    with sync_playwright() as pw:
        browser = pw.chromium.launch()

        def context(width, height, mobile=False):
            # bypass_csp: only to inject axe-core; the pages keep their CSP.
            return browser.new_context(viewport={"width": width, "height": height}, device_scale_factor=2 if mobile else 1,
                                       is_mobile=mobile, has_touch=mobile, bypass_csp=True, locale="fr-FR",
                                       timezone_id="Europe/Paris")

        # 1. Public site.
        for width, height, mobile in ((375, 812, True), (768, 1024, False), (1280, 900, False)):
            ctx = context(width, height, mobile)
            page = ctx.new_page()
            for lang in ("en", "fr"):
                resp = page.goto(f"{GAME}/?lang={lang}" if lang == "fr" else f"{GAME}/")
                check(resp.status == 200, f"public / {lang}: {resp.status}")
                check(resp.headers.get("content-security-policy", "").startswith("default-src 'none'"), "public: CSP")
                no_horizontal_scroll(page, f"public {lang} {width}")
                shot(page, f"public-home-{lang}-{width}")
            resp = page.goto(f"{GAME}/status")
            check(resp.status == 200, f"public /status: {resp.status}")
            shot(page, f"public-status-{width}")
            if width == 1280:
                axe(page, "public-status")
                page.goto(f"{GAME}/")
                axe(page, "public-home")
            ctx.close()

        # 2. In-game pages, at the size of the WebView.
        ctx = context(320, 464, True)
        page = ctx.new_page()
        for name, path in (("news", "//bf/web/notice/indexCtrl.php?os=2"),
                           ("credits", "//bf/web/info/html/credit.html?friendId=271828182&os=2"),
                           ("conditions", "/bf/web/terms.htm")):
            resp = page.goto(GAME + path)
            check(resp.status == 200, f"game {name}: {resp.status}")
            csp = resp.headers.get("content-security-policy", "")
            check("script-src" not in csp and "strict-transport-security" not in resp.headers, f"game {name}: headers")
            no_horizontal_scroll(page, f"game {name}")
            color = page.evaluate("getComputedStyle(document.body).color")
            background = page.evaluate("getComputedStyle(document.documentElement).backgroundColor")
            check(color != background, f"game {name}: text of the background colour")
            shot(page, f"game-{name}-320", full=True)
            axe(page, f"game-{name}")
        ctx.close()

        # 3. Admin.
        ctx = context(1280, 900)
        page = ctx.new_page()
        resp = page.goto(ADMIN + "/")
        check(page.url.endswith("/login"), f"admin: redirect to the login ({page.url})")
        check(resp.headers.get("cache-control") == "no-store", "admin: no-store")
        shot(page, "admin-login-1280")
        axe(page, "admin-login")
        page.fill("#login", "admin")
        page.fill("#password", "wrong password")
        page.click("button[type=submit]")
        check("Wrong username or password." in page.content(), "admin: wrong password refused")
        shot(page, "admin-login-rejected-1280")
        page.fill("#login", "admin")
        page.fill("#password", INITIAL)
        page.click("button[type=submit]")
        page.wait_for_url("**/password")
        check("has a temporary password" in page.content(), "admin: forced change")
        shot(page, "admin-change-force-1280")
        page.goto(ADMIN + "/audit-log")
        check(page.url.endswith("/password"), "admin: no page before the change")
        page.fill("#new", NEW_PASSWORD)
        page.fill("#confirm", NEW_PASSWORD)
        page.click("form[action='/password'] button[type=submit]")
        page.wait_for_url("**/?ok=password")
        check("Dashboard" in page.content(), "admin: dashboard")
        shot(page, "admin-dashboard-1280")
        axe(page, "admin-dashboard")
        # The home page, then its "Server details" (batch W14): the figures, "This week", the
        # overlay, the server (token API) and the latest actions with their link to the log.
        for name in ("title-todo", "title-game", "title-tasks", "title-weeks"):
            check(page.locator(f"#{name}").is_visible(), f"home: section {name}")
        check(page.locator(".btn-gold").count() <= 1, "home: one filled button at most")
        page.click("#server-details > summary")
        content = page.content()
        for text in ("Registered players", "Active over 24 h", "In game", "Started", "This week", "Weekly rollover",
                     "Vortex of the day", "Token API", "Latest actions"):
            check(text in content, f"dashboard: \"{text}\"")
        check(page.locator("#title-overlay").count() == 1 and page.locator("#title-server").count() == 1,
              "dashboard: Overlay and Server panels")
        check(page.locator("section[aria-labelledby=title-actions] a[href='/audit-log']").count() == 1,
              "dashboard: link to the log")
        check(page.locator(".dash-files").count() == 0 and "pending restart" not in content
              and "pending restart" not in content,
              "dashboard: empty overlay, nothing pending")
        # A file written by the admin (the Frontier Hunter event in service, read at startup):
        # the home page has it in "To do", and its row in the server details.
        hunter = "/challenges/frontier-hunter/event"
        page.goto(ADMIN + hunter + "?page=1")
        with page.expect_navigation():
            page.click("tbody tr:first-child td.actions a")
        with page.expect_navigation():
            page.click("#choice .form-actions button[name=op][value=save]")
        check("done=event" in page.url, f"event in service: write ({page.url})")
        page.goto(ADMIN + "/")
        content = page.content()
        row = page.locator(".dash-file", has=page.locator("a[href='/overlay/file/server/frontier_hunter.json']"))
        check(row.count() == 1 and "pending restart" in row.text_content(),
              "dashboard: the written file is listed, pending restart")
        check("1 change waits for a restart" in content, "home: the pending file is in To do")
        check("all applied" not in content, "dashboard: no \"all applied\" with a pending file")
        shot(page, "admin-dashboard-waiting-1280")
        axe(page, "admin-dashboard-waiting")
        # Second account, owner.
        page.goto(ADMIN + "/accounts/new")
        page.fill("#login", "samuel")
        page.fill("#display_name", "Samuel")
        page.check("input[name=role][value=owner]")
        page.click("form[action='/accounts/new'] button[type=submit]")
        secret = page.locator("#temporary-password").inner_text()
        check(re.fullmatch(r"[A-Za-z0-9]{20}", secret) is not None, "admin: temporary password of the second account")
        shot(page, "admin-account-created-1280")
        page.goto(ADMIN + "/accounts")
        check("samuel" in page.content(), "admin: list of the accounts")
        shot(page, "admin-accounts-1280")
        page.goto(ADMIN + "/audit-log")
        content = page.content()
        check("accounts.create" in content and "auth.password.change" in content, "admin: log of the creations")
        check(secret not in content and NEW_PASSWORD not in content, "admin: no password in the log")
        shot(page, "admin-journal-1280")
        axe(page, "admin-journal")
        page.goto(ADMIN + "/styleguide")
        shot(page, "admin-gallery-1280")
        page.goto(ADMIN + "/game-pages")
        page.wait_for_timeout(800)
        shot(page, "admin-pages-game-1280")
        page.goto(ADMIN + "/system")
        shot(page, "admin-configuration-1280")
        # The second owner: forced change at the first login.
        other = browser.new_context(viewport={"width": 1280, "height": 900})
        op = other.new_page()
        op.goto(ADMIN + "/login")
        op.fill("#login", "samuel")
        op.fill("#password", secret)
        op.click("button[type=submit]")
        op.wait_for_url("**/password")
        check("Choose your password" in op.content(), "second account: forced change")
        other.close()
        # A viewer: the dashboard without the log (neither its latest actions nor its link).
        page.goto(ADMIN + "/accounts/new")
        page.fill("#login", "reader")
        page.fill("#display_name", "Reader")
        page.check("input[name=role][value=viewer]")
        page.click("form[action='/accounts/new'] button[type=submit]")
        viewer_secret = page.locator("#temporary-password").inner_text()
        other = browser.new_context(viewport={"width": 1280, "height": 900}, locale="fr-FR")
        vp = other.new_page()
        vp.goto(ADMIN + "/login")
        vp.fill("#login", "reader")
        vp.fill("#password", viewer_secret)
        vp.click("button[type=submit]")
        vp.wait_for_url("**/password")
        vp.fill("#new", NEW_PASSWORD + " reader")
        vp.fill("#confirm", NEW_PASSWORD + " reader")
        vp.click("form[action='/password'] button[type=submit]")
        vp.wait_for_url("**/?ok=password")
        content = vp.content()
        check("Registered players" in content and vp.locator("#title-overlay").count() == 1 and "Token API" in content,
              "viewer: dashboard (figures, overlay, server)")
        check(vp.locator("#title-actions").count() == 0 and vp.locator("a[href='/audit-log']").count() == 0 and "Latest actions" not in content,
              "viewer: neither latest actions nor link to the log")
        shot(vp, "admin-dashboard-reader-1280")
        # The language switch of the account bar: this browser chooses French (cookie), the
        # same dashboard comes back in French, still without the log.
        vp.click(".account-btn")
        with vp.expect_navigation():
            vp.click("form[action='/lang'] button[name=lang][value=fr]")
        content = vp.content()
        check(vp.url == ADMIN + "/", f"viewer: back to the dashboard after the switch ({vp.url})")
        check('<html lang="fr"' in content and "Joueurs inscrits" in content and "API à jeton" in content
              and "Dernières actions" not in content and "Registered players" not in content,
              "viewer: dashboard in French after the language switch")
        check(vp.locator("form[action='/lang'] button[name=lang][value=en]").count() == 1,
              "viewer: switch back to English offered")
        shot(vp, "admin-dashboard-reader-fr-1280")
        other.close()

        # Same pages on tablet and mobile (session kept).
        state = ctx.storage_state()
        for width, height, mobile in ((768, 1024, False), (375, 812, True)):
            c2 = browser.new_context(viewport={"width": width, "height": height}, device_scale_factor=2 if mobile else 1,
                                     is_mobile=mobile, has_touch=mobile, storage_state=state, locale="fr-FR")
            p2 = c2.new_page()
            for name, path in (("dashboard", "/"), ("journal", "/audit-log"), ("accounts", "/accounts"), ("gallery", "/styleguide")):
                p2.goto(ADMIN + path)
                no_horizontal_scroll(p2, f"admin {name} {width}")
                shot(p2, f"admin-{name}-{width}")
            if mobile:
                p2.goto(ADMIN + "/")
                p2.click(".menu-btn")
                p2.wait_for_timeout(400)
                check(p2.evaluate("document.getElementById('nav-dialog').open"), "admin mobile: menu")
                shot(p2, "admin-menu-375", full=False)
            c2.close()

        # The file written above is removed: the overlay is empty again, nothing is pending.
        page.goto(ADMIN + hunter)
        page.click("form[aria-label=\"Back to the original event\"] button[type=submit]")
        page.wait_for_selector("dialog[open] #confirm-ok", timeout=5000)
        with page.expect_navigation():
            page.click("dialog[open] #confirm-ok")
        check("done=origin" in page.url, f"event in service: back to the original ({page.url})")
        page.goto(ADMIN + "/")
        content = page.content()
        check(page.locator(".dash-files").count() == 0 and "pending restart" not in content
              and "pending restart" not in content,
              "dashboard: nothing pending after the return to the original")

        # Sign-out.
        page.goto(ADMIN + "/")
        page.click(".account-btn")
        page.click("form[action='/logout'] button")
        page.wait_for_url("**/login?ok=signed-out")
        check("You are signed out." in page.content(), "admin: sign-out")
        shot(page, "admin-logout-1280")
        ctx.close()
        browser.close()

    with open(os.path.join(OUT, f"{PREFIX}report.json"), "w") as f:
        json.dump(report, f, ensure_ascii=False, indent=2)
    print(f"{len(report['pages'])} screenshot(s), {len(failures)} failure(s)", flush=True)
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
