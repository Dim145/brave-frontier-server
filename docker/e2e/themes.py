"""Browser test of the "Themes" module (batches T2 and T3, docs/web/themes.md), Playwright in a container.

Run by scripts/web-e2e.sh (BF_E2E_SCRIPT=docker/e2e/themes.py BF_E2E_PREFIX=themes-) in
the pinned Playwright image, on the Docker network of a fresh stack ("admin" account never
logged in, fresh database: the switches are written in the test stack, never in bf-dev). A
local TCP relay presents the admin to the browser as an SSH tunnel (127.0.0.1:9091),
like docker/e2e/batch135.py.

Flow:
  1. login with the initial account, forced change;
  2a. "Dress the game for an occasion": what, when (the sentence follows what is typed), check;
  2. the module's home page without a theme (no switch: responses of the C++ server), the new form;
  3. a theme created from the archived theme "Christmas 2016": its slots (file of the
     theme and of the game side by side, each image loaded), the footer sprite sheet and its
     cutting, the composed home screen;
  3a. its links (batch T4): the first choice of each kind offered, three at most;
  4. the theme enabled with its links: "What goes with it" (one row per link, read back in the
     form); the timeline and "The game over the same period" (a row linked to the theme); then
     served by the manual switch (confirmation): the served state and the log; "Force a
     reload";
  4a. the Calendar: the "Themes" column, the served theme, the link to its page;
  5. these pages at 375 px (no horizontal scrolling, every button named); axe-core
     (WCAG 2.2 AA) without violation on each, at 1280 and at 375 px.

Variables: BF_E2E_HOST, BF_E2E_ADMIN_PASSWORD, BF_E2E_NEW_PASSWORD, BF_E2E_PREFIX (themes-),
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
NEW_PASSWORD = os.environ.get("BF_E2E_NEW_PASSWORD", "Browser test of the themes module")
PREFIX = os.environ.get("BF_E2E_PREFIX", "themes-")
OUT = os.environ.get("BF_E2E_OUT", "/out")
AXE = "/vendor/axe.min.js"
# The archived theme's name, as the admin gives it in English (internal/webadmin/themes, presetLabels).
PRESET_NAME = "Christmas 2016"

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


def expert(page):
    """Opens the folded expert part of the page, if there is one."""
    page.evaluate("() => { const d = document.querySelector('#expert'); if (d) d.open = true; }")


def text(page):
    """The text of the page (not its HTML: quotes unescaped; not its rendering: no CSS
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

        # 1. Login, forced change.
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
        else:
            note("account already logged in once: password changed")
            page.goto(ADMIN + "/login")
            page.fill("#login", "admin")
            page.fill("#password", NEW_PASSWORD)
            submit(page, "button[type=submit]")
            check("/login" not in page.url, "login")

        # 2. The home page without a theme, the menu, the new form.
        page.goto(ADMIN + "/")
        check(page.locator("nav a[href='/themes']").count() >= 1, "menu: entry \"Themes\"")
        page.goto(ADMIN + "/themes")
        body = text(page)
        check("no switch has ever happened" in body, "home page: no switch")
        check("Two launches per switch" in body, "home page: the limit of the second launch")
        check("Service disabled" not in body, "home page: service running (game table read)")
        check("No theme yet" in body and "Its own look" in body, "home page: the original look, no theme")
        check(page.locator("#state a.btn-gold[href$='/themes/dress']").count() == 1, "home page: \"Dress the game for an occasion\"")
        shot(page, "home-empty-1280")
        axe(page, "home-empty")
        unnamed_buttons(page, "accueil-vide 1280")
        page.goto(ADMIN + "/themes/new")
        shot(page, "new-1280")
        axe(page, "new")

        # 2a. "Dress the game for an occasion": what, when, check. Nothing is written here.
        page.goto(ADMIN + "/themes/dress")
        shot(page, "dress-what-1280")
        axe(page, "dress-what")
        page.check("input[name=what][value='archive-christmas2016']")
        submit(page, "form[action='/themes/dress/when'] button[type=submit]")
        check(page.input_value("#th-start").endswith("12-24T00:00"), f"dress: suggested start {page.input_value('#th-start')}")
        page.uncheck("input[name=yearly]")
        page.fill("#th-end", page.input_value("#th-start")[:8] + "28T23:59")
        page.locator("#th-live strong", has_text="28 Dec").wait_for(timeout=5000)
        shot(page, "dress-when-1280")
        axe(page, "dress-when")
        submit(page, "form[data-dress-when] .savebar button[type=submit]")
        check("Schedule \"Christmas 2016\"" in text(page), "dress: the button says what it does")
        shot(page, "dress-check-1280")
        axe(page, "dress-check")

        # 3. The archived theme "Christmas 2016".
        page.goto(ADMIN + "/themes")
        expert(page)
        submit(page, "form[action='/themes/preset']:has(input[value='christmas2016']) button[type=submit]")
        m = re.search(r"/themes/(\d+)\?done=(preset[a-z-]*)", page.url)
        check(m is not None, f"preset: {page.url}")
        tid = m.group(1) if m else "1"
        if m and m.group(2) != "preset":
            note(f"incomplete preset: {page.inner_text('main')[:400]}")
        body = text(page)
        html = page.content()
        for want in ["content/_Holiday2016/common/base.jpg", "content/_Holiday2016/footer/footer_btn.png",
                     "content/_Holiday2016/home/character_frame.png"]:
            check(want in html, f"theme: {want!r} missing")
        for want in ["Footer sprite sheet", "approximate"]:
            check(want in body, f"theme: {want!r} missing")
        if "xmas_title_zeruiah" not in html:
            note("title background of the preset missing from the content (wallpaper/xmas_title_zeruiah.jpg)")
        n = images_loaded(page, "theme")
        note(f"theme page: {n} images loaded")
        preview = page.locator(".th-now img[src*='/themes/%s/preview']" % tid).first.evaluate("i => [i.naturalWidth, i.naturalHeight]")
        check(preview == [320, 568], f"composed preview: {preview}")
        frames = page.locator("#footer rect").count()
        check(frames >= 20, f"cutting of the footer: {frames} frames")
        shot(page, "christmas-1280")
        expert(page)
        part(page, "#slot-squad_frame", "christmas-cadre-1280")
        part(page, "#footer", "christmas-pied-1280")
        part(page, ".th-now", "christmas-preview-home")
        axe(page, "christmas")
        unnamed_buttons(page, "noel 1280")
        check(page.locator("#game-background[data-pick='images:common'][data-pick-path='folder']").count() == 1, "image picker of the background")

        # 3a. Links (batch T4): the first choice of each kind offered, three at most.
        selects = page.locator("select[name=link]").count()
        check(selects == 3, f"links: {selects} lists for a theme without a link (3 expected)")
        groups = page.evaluate("""() => [...document.querySelectorAll('#f-link-1 optgroup')].map(g => ({
            label: g.label, n: g.querySelectorAll('option').length,
            first: g.querySelector('option') ? [g.querySelector('option').value, g.querySelector('option').textContent.trim()] : null}))""")
        note("kinds of links: " + ", ".join(f"{g['label']} ({g['n']})" for g in groups))
        chosen = [g for g in groups if g["first"]][:min(3, selects)]
        for i, g in enumerate(chosen, 1):
            page.select_option(f"#f-link-{i}", g["first"][0])
        note("links chosen: " + "; ".join(f"{g['label']}: {g['first'][1]}" for g in chosen))
        if not chosen:
            note("no kind of link offers a choice: links not tried")

        # 4. Enabled (with its links); then served by the manual switch.
        expert(page)
        page.check("#f-active")
        submit(page, "#settings button[type=submit]")
        check("done=saved" in page.url, f"activation: {page.url}")
        if chosen:
            rows = page.locator("#links tbody tr").count()
            check(rows == len(chosen), f"\"What goes with it\": {rows} row(s) for {len(chosen)} link(s)")
            links_text = page.inner_text("#links")
            check("unknown kind" not in links_text and "kind unknown" not in links_text,
                  f"\"What goes with it\": unknown kind: {links_text[:300]}")
            kept = [page.locator(f"#f-link-{i}").input_value() for i in range(1, len(chosen) + 1)]
            check(kept == [g["first"][0] for g in chosen], f"links read back in the form: {kept}")
            expert(page)
            check(page.locator("select[name=link]").count() == min(len(chosen) + 2, 8), "links: two more empty lists after saving")
            part(page, "#links", "christmas-links-1280")
            shot(page, "christmas-with-links-1280")
            axe(page, "christmas-links")
            unnamed_buttons(page, "noel-liens 1280")
        check("every year, from 1 December at 00:00 to 31 December at 23:59" in text(page), "theme: the rule in words")
        page.goto(ADMIN + "/themes")
        expert(page)
        body = text(page)
        check(page.locator("table:has(#legend-timeline) tbody tr").count() >= 1, "timeline: the December window")
        check("Next planned change" in body, "list: \"Next planned change\"")
        check(page.locator("#title-game").count() == 1, "timeline: \"The game over the same period\"")
        game = page.locator("table:has(#legend-game) tbody tr")
        note(f"the game over the same period: {game.count()} row(s)")
        if chosen:
            linked = page.locator("table:has(#legend-game) tbody tr:has(td[data-label='Themes'] a)")
            texts = [linked.nth(i).inner_text() for i in range(linked.count())]
            check(any(PRESET_NAME in t for t in texts), f"the game over the same period: no row linked to {PRESET_NAME} ({len(texts)} linked)")
            note("linked game rows: " + " | ".join(re.sub(r"\s+", " ", t)[:120] for t in texts))
        part(page, "#timeline", "frise-1280")
        # In December the calendar already serves the preset (its window: 1 to 31 December). The
        # manual switch then changes nothing that is served and adds no row to the log: the row
        # that names the preset is the calendar's.
        by_calendar = PRESET_NAME in page.inner_text("#audit-log")
        note(f"preset already served by the calendar before the manual switch: {by_calendar}")
        page.check("input[name=mode][value=theme]")
        page.select_option("#b-theme", tid)
        confirm(page, "form[action='/themes/switch'][data-confirm] button[type=submit]", "Switch")
        check("done=switch" in page.url, f"switch: {page.url}")
        check(PRESET_NAME in page.inner_text("#state") and "chose it by hand" in page.inner_text("#state"), "home page: what the game wears now, and why")
        expert(page)
        state_text = page.inner_text("#technical")
        check(PRESET_NAME in state_text and "manual switch" in state_text and "served manually" in state_text, f"state after the switch: {state_text[:300]}")
        ident = re.search(r"\bId\s+(\d+)", state_text)
        check(ident is not None, "state: id of the switch")
        log = page.inner_text("#audit-log")
        reason = "calendar" if by_calendar else "manual switch"
        check(reason in log and PRESET_NAME in log, f"log ({reason} expected): {log[:300]}")
        part(page, "#state", "status-1280")
        part(page, "#technical", "technical-1280")
        part(page, "#audit-log", "journal-1280")
        shot(page, "home-served-1280")
        axe(page, "home-served")
        confirm(page, "form[action='/themes/reload'] button[type=submit]", "Force")
        check("done=reloaded" in page.url, f"reload: {page.url}")
        expert(page)
        rows = page.locator("#audit-log tbody tr").count()
        check(rows == 2 and "forced reload" in page.inner_text("#audit-log"), f"log after the reload: {rows} rows")
        part(page, "#audit-log", "journal-recharge-1280")

        # 4a. Calendar (batch T4): the "Themes" column and the served theme.
        page.goto(ADMIN + "/calendar?details=1")
        check(page.locator("table.calendar thead th", has_text="Themes").count() == 1, "Calendar: column \"Themes\"")
        served = page.locator("dt:has-text('Seasonal theme') + dd")
        check(served.count() == 1, "Calendar: \"Seasonal theme\"")
        if served.count():
            served_text = served.inner_text()
            check(f"served: {PRESET_NAME}" in served_text, f"Calendar: served theme: {served_text[:300]}")
        cells = page.locator("table.calendar tbody td.link-lines:has(a[href$='/themes/%s'])" % tid).count()
        note(f"Calendar: {PRESET_NAME} in {cells} week(s)")
        links = page.locator("a[href$='/themes/%s']" % tid)
        if links.count():
            with page.expect_navigation():
                links.first.click()
            check(page.url.rstrip("/").endswith(f"/themes/{tid}"), f"Calendar: link to the theme: {page.url}")
            page.goto(ADMIN + "/calendar?details=1")
        shot(page, "calendar-1280")
        axe(page, "calendar")
        unnamed_buttons(page, "calendrier 1280")

        # 5. Phone (375 px).
        state = ctx.storage_state()
        small = context(375, 812, True, state)
        p = small.new_page()
        for path, name in [("/themes", "home"), (f"/themes/{tid}", "christmas"), ("/themes/dress", "dress-what"),
                           (f"/themes/dress/when?what=theme-{tid}", "dress-when"), (f"/themes/dress/check?what=theme-{tid}", "dress-check"), ("/themes/new", "new"), ("/calendar", "calendar")]:
            p.goto(ADMIN + path)
            p.wait_for_timeout(600)
            no_horizontal_scroll(p, f"{name} 375")
            unnamed_buttons(p, f"{name} 375")
            shot(p, f"{name}-375")
            if name == "christmas" and chosen:
                part(p, "#links", "christmas-links-375")
            axe(p, f"{name}-375")
        small.close()
        browser.close()

    with open(os.path.join(OUT, f"{PREFIX}report.json"), "w") as f:
        json.dump(report, f, ensure_ascii=False, indent=1)
    print(f"{len(failures)} failure(s)", flush=True)
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
