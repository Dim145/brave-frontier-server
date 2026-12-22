"""Browser test of the "Guild raids" module (batch R10, docs/web/guild-raids.md), Playwright in a container.

Run by scripts/web-e2e.sh (BF_E2E_SCRIPT=docker/e2e/guild_raids.py BF_E2E_PREFIX=guild-raids-) in
the pinned Playwright image, on the Docker network of a fresh stack ("admin" account never logged in,
fresh database: the seasons are written in the test stack, never in bf-dev). Local TCP relay:
the admin presents itself to the browser as an SSH tunnel (127.0.0.1:9091), like themes.py.

Flow:
  1. login with the initial account, forced change; the "Guild raids" entry of the menu;
  2. the home page without a season (state of the mode and of the data, empty state);
  3. the guided steps (map and opponent, dates, check), the dates with the keyboard: Tab from field to
     field (order and visible focus), an error (0 rounds) sent with Enter: error summary, focus on the
     summary, field marked; then the season scheduled and its "And now?" page;
  4. the list, the season's page, the opponent switched (ghost only), the removal (sensitive
     mode opened by the login);
  5. these pages at 375 px (no horizontal scrolling, every button named); axe-core (WCAG 2.2 AA)
     without violation on each, at 1280 and at 375 px.

Variables: BF_E2E_HOST, BF_E2E_ADMIN_PASSWORD, BF_E2E_NEW_PASSWORD, BF_E2E_PREFIX (guild-raids-),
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
NEW_PASSWORD = os.environ.get("BF_E2E_NEW_PASSWORD", "Browser test of the guild raids")
PREFIX = os.environ.get("BF_E2E_PREFIX", "guild-raids-")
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
        print("FAIL", message, flush=True)
    return cond


def note(message):
    report["notes"].append(message)
    print("note", message, flush=True)


def shot(page, name, full=True):
    path = os.path.join(OUT, f"{PREFIX}{name}.png")
    page.screenshot(path=path, full_page=full)
    report["pages"].append({"capture": os.path.basename(path), "url": page.url})
    print("capture", os.path.basename(path), flush=True)


def part(page, selector, name):
    path = os.path.join(OUT, f"{PREFIX}{name}.png")
    page.locator(selector).first.scroll_into_view_if_needed()
    page.locator(selector).first.screenshot(path=path)
    report["pages"].append({"capture": os.path.basename(path), "url": page.url})
    print("capture", os.path.basename(path), flush=True)


def no_horizontal_scroll(page, label):
    width = page.evaluate("document.documentElement.scrollWidth - document.documentElement.clientWidth")
    culprits = []
    if width > 1:
        culprits = page.evaluate("""() => {
            const w = document.documentElement.clientWidth, out = [];
            for (const el of document.querySelectorAll('body *')) {
                const r = el.getBoundingClientRect();
                if (r.width === 0 || r.right <= w + 1 || el.closest('[tabindex="0"][role=region], dialog:not([open])')) continue;
                if ([...el.children].some(c => c.getBoundingClientRect().right > w + 1)) continue;
                out.push(el.tagName.toLowerCase() + (el.id ? '#' + el.id : '') + (el.className && typeof el.className === 'string' ? '.' + el.className.trim().split(/\\s+/).join('.') : '') + ' +' + Math.round(r.right - w) + 'px');
                if (out.length >= 6) break;
            }
            return out;
        }""")
    check(width <= 1, f"{label}: horizontal scrolling of {width} px {culprits}")


def axe(page, label):
    """axe-core, WCAG 2.2 AA: no violation, of whatever severity."""
    if not check(os.path.exists(AXE), "axe-core missing"):
        return
    page.add_script_tag(path=AXE)
    result = page.evaluate("""async () => {
        const r = await axe.run(document, {runOnly: {type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa']}});
        return r.violations.map(v => ({id: v.id, impact: v.impact, nodes: v.nodes.length,
            targets: v.nodes.slice(0, 3).map(n => n.target.join(' '))}));
    }""")
    report["axe"][label] = result
    check(not result, f"axe {label}: {json.dumps(result, ensure_ascii=False)}")


def unnamed_buttons(page, label):
    names = page.evaluate("""() => [...document.querySelectorAll('button, [role=button]')]
        .filter(b => b.offsetParent !== null || getComputedStyle(b).position === 'fixed')
        .filter(b => !(b.getAttribute('aria-label') || b.textContent.trim() || b.title))
        .map(b => b.outerHTML.slice(0, 120))""")
    check(not names, f"{label}: button(s) without a name: {names}")


def images_loaded(page, label):
    """Each image of the page is loaded (non-zero natural width)."""
    page.evaluate("""() => Promise.all([...document.images].map(i => { i.loading = 'eager';
        return i.complete ? 0 : new Promise(r => { i.onload = i.onerror = r; }); }))""")
    broken = page.evaluate("() => [...document.images].filter(i => !i.naturalWidth).map(i => i.getAttribute('src'))")
    check(not broken, f"{label}: image(s) not loaded {broken}")
    return page.evaluate("() => document.images.length")


def submit(page, selector):
    with page.expect_navigation():
        page.click(selector)


def confirm(page, selector, ok_text):
    """A form with a confirmation (data-confirm): the button, then the one of the <dialog>."""
    page.click(selector)
    dlg = page.locator("dialog[open]")
    dlg.wait_for(timeout=5000)
    with page.expect_navigation():
        dlg.locator("#confirm-ok").click()
    return ok_text


def focus_info(page):
    return page.evaluate("""() => { const a = document.activeElement; if (!a) return null;
        const s = getComputedStyle(a); return {id: a.id || a.name || a.tagName.toLowerCase(),
        visible: (s.outlineStyle !== 'none' && parseFloat(s.outlineWidth) > 0) || s.boxShadow !== 'none'}; }""")


def text(page):
    """The text of the page (not its HTML: apostrophes unescaped; not its rendering: no CSS
    text-transform)."""
    return page.text_content("body")


def main():
    os.makedirs(OUT, exist_ok=True)
    relay(9091, HOST, 9091)
    with sync_playwright() as pw:
        browser = pw.chromium.launch()

        def context(width, height, mobile=False, state=None):
            return browser.new_context(viewport={"width": width, "height": height}, device_scale_factor=2 if mobile else 1,
                                       is_mobile=mobile, has_touch=mobile, bypass_csp=True, locale="fr-FR", timezone_id="Europe/Paris",
                                       storage_state=state)

        # 1. Login, forced change, menu.
        ctx = context(1280, 900)
        page = ctx.new_page()
        page.goto(ADMIN + "/login")
        page.fill("#login", "admin")
        page.fill("#password", INITIAL)
        submit(page, "button[type=submit]")
        if "/password" in page.url:
            page.fill("#new", NEW_PASSWORD)
            page.fill("#confirm", NEW_PASSWORD)
            page.click("form[action='/password'] button[type=submit]")
            page.wait_for_url("**/?ok=password")
        page.goto(ADMIN + "/")
        check(page.locator("nav a[href='/guild-raids']").count() >= 1, "menu: entry \"Guild raids\"")

        # 2. The home page without a season.
        page.goto(ADMIN + "/guild-raids")
        body = text(page)
        check("No season" in body, "home page: empty state")
        check("server/guild_raid.json" in body, "home page: state of the data")
        shot(page, "home-empty-1280")
        axe(page, "home-empty")
        unnamed_buttons(page, "accueil-vide 1280")

        # 3. The form with the keyboard.
        page.goto(ADMIN + "/guild-raids/season/new")
        shot(page, "new-1280")
        axe(page, "new")
        submit(page, ".savebar button.btn-gold")
        check("/season/when" in page.url, f"second step: {page.url}")
        page.evaluate("() => document.querySelectorAll('main details').forEach(d => { d.open = true })")
        shot(page, "when-1280")
        axe(page, "when")
        page.focus("#start")
        order, hidden = [], []
        for _ in range(24):
            f = focus_info(page)
            if f and f["id"] == "body":
                break  # the tabbing leaves the page (after the last link)
            if f and (not order or order[-1] != f["id"]):
                # A datetime-local field takes one stop per segment (day, month…): only one counted.
                order.append(f["id"])
                if f["id"] == "start":
                    # Chromium highlights the segment; :focus-visible does not apply to the host (no
                    # gold outline): screenshot for the report, no failure.
                    part(page, "#start", "keyboard-date-1280")
                    if not f["visible"]:
                        note("keyboard: date field without a gold outline (segment highlighted by the browser)")
                elif not f["visible"]:
                    hidden.append(f["id"])
            page.keyboard.press("Tab")
        note(f"keyboard order: {order}")
        for want in ["start", "rounds", "match_count", "preparation", "close", "battle"]:
            check(want in order, f"keyboard: field {want} missing from the tab order")
        check(order[:3] == ["start", "rounds", "match_count"], f"keyboard: order {order[:3]}")
        check(not hidden, f"keyboard: invisible focus on {hidden}")
        page.fill("#rounds", "0")
        page.focus("#rounds")
        with page.expect_navigation():
            page.keyboard.press("Enter")
        body = text(page)
        check("error(s) to fix" in body, "error: error summary")
        check(page.locator("#rounds[aria-invalid=true]").count() == 1, "error: rounds field marked")
        page.wait_for_timeout(300)
        active = page.evaluate("() => document.activeElement && (document.activeElement.className + ' ' + document.activeElement.id)")
        check(active and ("error-summary" in active or "rounds" in active), f"error: focus on the summary or the field ({active})")
        shot(page, "new-error-1280")
        axe(page, "new-error")
        page.fill("#rounds", "2")
        page.focus(".savebar button.btn-gold")
        with page.expect_navigation():
            page.keyboard.press("Enter")
        check("/season/check" in page.url, f"check step: {page.url}")
        shot(page, "check-1280")
        axe(page, "check")
        page.focus(".savebar button.btn-gold")
        with page.expect_navigation():
            page.keyboard.press("Enter")
        check("/guild-raids/season/1/scheduled" in page.url and "And now?" in text(page), f"scheduling: {page.url}")
        axe(page, "scheduled")
        page.goto(ADMIN + "/guild-raids")
        check("/guild-raids/season/1" in page.content(), "list: season 1")
        shot(page, "list-1280")
        axe(page, "list")

        # 4. The season: matches, opponent, removal.
        page.goto(ADMIN + "/guild-raids/season/1")
        body = page.content()
        check("2-1" in body, "season: match 2-1")
        shot(page, "season-1280")
        axe(page, "season")
        unnamed_buttons(page, "saison 1280")
        submit(page, "form[action='/guild-raids/season/1/opponent'] button[type=submit]")
        check("Every guild faces its own ghost." in text(page), "opponent: ghost only")
        shot(page, "season-ghost-1280")

        # 5. Phone (375 px), before the removal.
        state = ctx.storage_state()
        small = context(375, 812, True, state)
        p = small.new_page()
        for path, name in [("/guild-raids", "home"), ("/guild-raids/season/new", "new"), ("/guild-raids/season/1", "season")]:
            p.goto(ADMIN + path)
            p.wait_for_timeout(600)
            no_horizontal_scroll(p, f"{name} 375")
            unnamed_buttons(p, f"{name} 375")
            shot(p, f"{name}-375")
            axe(p, f"{name}-375")
        small.close()

        page.goto(ADMIN + "/guild-raids/season/1")
        submit(page, "form[action='/guild-raids/season/1/delete'] button[type=submit]")
        if "/reauth" in page.url:
            note("removal: re-authentication asked")
            page.fill("#password", NEW_PASSWORD)
            submit(page, "form[action='/reauth'] button[type=submit]")
            if "/reauth/resume" in page.url:  # the form was kept: sent with one click
                submit(page, "button[name=op][value=send]")
        check("done=deleted" in page.url or "Season removed." in text(page), f"removal: {page.url}")
        check("No season" in text(page), "removal: empty list")
        shot(page, "removal-1280")
        browser.close()

    with open(os.path.join(OUT, f"{PREFIX}report.json"), "w") as f:
        json.dump(report, f, ensure_ascii=False, indent=1)
    print(f"{len(failures)} failure(s)", flush=True)
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
