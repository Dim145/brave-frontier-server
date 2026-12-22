"""Browser test of the "Public site" page of the admin (batch W12), Playwright in a container.

Run by scripts/web-e2e.sh (BF_E2E_SCRIPT=docker/e2e/w12_admin.py) in the pinned Playwright
image, on the Docker network of a fresh stack ("admin" account never logged in) whose public
site is on. A local TCP relay shows the admin to the browser as an SSH tunnel would
(127.0.0.1:9091), as docker/e2e/w9.py does.

Flow (real test):
  1. login of the initial account, forced change; the menu leads to "Public site";
  2. the page at 1280 px: state (switch, language, public address, indexing, proxies), what
     the site shows (visible and hidden gates, units, announcements, free pages), caches,
     settings (twenty-one fields), free pages, preview; the content policy is that of the
     other admin pages, without a frame, and the console stays silent; the language switch
     shows the page in French, then back in English;
  3. a rejection: an ftp:// address shows next to its field, which takes the focus; the
     public site has not changed;
  4. "Preview": the typed values are rendered (restricted Markdown), nothing is written;
  5. a write, read back at once on the public site (game port), in both languages; the
     audit log keeps a trace of it;
  6. "Flush the site cache": the count of rendered pages drops to zero; audit log;
  7. "Restore the default value", with its confirmation: the site gets its name back;
  8. indexing: opened then closed again, robots.txt follows;
  9. an "Open" link leads to the public page (with BF_E2E_BASE_URL);
 10. 375, 768 and 1280 px: no horizontal scrolling, 44 px targets on a phone, axe-core
     (WCAG 2.2 AA) without any violation; screenshots.

Variables: BF_E2E_HOST, BF_E2E_ADMIN_PASSWORD, BF_E2E_NEW_PASSWORD, BF_E2E_PREFIX
(w12-admin-), BF_E2E_OUT (/out), BF_E2E_BASE_URL (the stack's value of BF_WEB_BASE_URL;
empty: the "Open" links are paths). Exit code 0 if everything passes.
"""
import json
import os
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
NEW_PASSWORD = os.environ.get("BF_E2E_NEW_PASSWORD", "Browser test of the W12 public site")
PREFIX = os.environ.get("BF_E2E_PREFIX", "w12-admin-")
OUT = os.environ.get("BF_E2E_OUT", "/out")
BASE_URL = os.environ.get("BF_E2E_BASE_URL", "").rstrip("/")
AXE = "/vendor/axe.min.js"
NAME = "Grand Gaia Reborn"
# The French tagline: a site text in French, written in the French field and read back on the
# French public site.
TAGLINE = "Un serveur de fans, relu par l'essai."

failures = []
report = {"pages": [], "axe": {}, "failures": failures, "notes": [], "measures": {}}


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
    """axe-core, WCAG 2.2 AA: no violation, whatever its severity."""
    if not os.path.exists(AXE):
        note("axe-core missing")
        return
    page.add_script_tag(path=AXE)
    result = page.evaluate("""async () => {
        const r = await axe.run(document, {runOnly: {type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21aa', 'wcag22aa']}});
        return r.violations.map(v => ({id: v.id, impact: v.impact, nodes: v.nodes.length,
            targets: v.nodes.slice(0, 4).map(n => n.target.join(' '))}));
    }""")
    report["axe"][label] = result
    check(not result, f"axe {label}: {json.dumps(result, ensure_ascii=False)}")


def small_targets(page):
    """The controls of the page content under 44 px high (buttons, button links, fields, lists)."""
    return page.evaluate("""() => [...document.querySelectorAll('main .btn, main input:not([type=hidden]), main select, main textarea')]
        .filter(e => e.getClientRects().length && getComputedStyle(e).visibility !== 'hidden' && !e.closest('.visually-hidden') && !e.classList.contains('visually-hidden'))
        .map(e => ({what: (e.textContent.trim() || e.name || e.id).slice(0, 32), h: Math.round(e.getBoundingClientRect().height)}))
        .filter(e => e.h < 44)""")


def confirm(page):
    page.wait_for_selector("dialog[open] #confirm-ok", timeout=5000)
    with page.expect_navigation():
        page.click("dialog[open] #confirm-ok")


def submit(page, selector):
    with page.expect_navigation():
        page.click(selector)


def public(path):
    """A page of the public site, read on the game port as a visitor."""
    with urllib.request.urlopen(GAME + path, timeout=10) as r:
        return r.status, r.read().decode("utf-8")


def stat(page, label):
    """The value of a number tile, by its label."""
    return page.evaluate("""label => { const t = [...document.querySelectorAll('.stat')].find(s => s.querySelector('.stat-label').textContent.trim() === label);
        return t ? t.querySelector('.stat-value').textContent.trim() : null; }""", label)


def number(text):
    return int("".join(c for c in (text or "") if c.isdigit()) or -1)


def main():
    os.makedirs(OUT, exist_ok=True)
    relay(9091, HOST, 9091)
    status, home = public("/")
    check(status == 200 and NAME not in home, "public site before: served, with its default name")
    with sync_playwright() as pw:
        browser = pw.chromium.launch()

        def context(width, height, mobile=False, state=None, bypass=False):
            return browser.new_context(viewport={"width": width, "height": height}, device_scale_factor=2 if mobile else 1,
                                       is_mobile=mobile, has_touch=mobile, bypass_csp=bypass, locale="en-US",
                                       timezone_id="Europe/Paris", storage_state=state)

        # 1. Login, forced change; the menu.
        ctx = context(1280, 900)
        page = ctx.new_page()
        console = []
        page.on("console", lambda m: console.append(m.text) if m.type == "error" and "Cross-Origin-Opener-Policy" not in m.text else None)
        page.on("pageerror", lambda e: console.append(str(e)))
        page.goto(ADMIN + "/login")
        page.fill("#login", "admin")
        page.fill("#password", INITIAL)
        submit(page, "button[type=submit]")
        if page.url.endswith("/password"):
            page.fill("#new", NEW_PASSWORD)
            page.fill("#confirm", NEW_PASSWORD)
            page.click("form[action='/password'] button[type=submit]")
            page.wait_for_url("**/?ok=password")
        else:
            # Stack already used by this flow: the password was changed.
            note("stack already used: login with the flow's password")
            page.fill("#login", "admin")
            page.fill("#password", NEW_PASSWORD)
            submit(page, "button[type=submit]")
            page.goto(ADMIN + "/")
        link = page.locator("nav a[href='/public-site']").first
        check(link.count() == 1 and "Public site" in link.text_content(), "menu: \"Public site\" entry")
        other = page.goto(ADMIN + "/pages")
        csp_other = other.headers.get("content-security-policy", "")

        # 2. The page.
        start = time.perf_counter()
        response = page.goto(ADMIN + "/public-site", wait_until="networkidle")
        page.evaluate("document.querySelectorAll('main details').forEach(d => { d.open = true; })")
        report["measures"]["page_ms"] = round((time.perf_counter() - start) * 1000, 1)
        csp = response.headers.get("content-security-policy", "")
        check(response.status == 200, f"page: status {response.status}")
        check(csp == csp_other and "default-src 'none'" in csp and "unsafe-inline" not in csp and "unsafe-eval" not in csp,
              f"content policy: {csp!r} (other pages: {csp_other!r})")
        note(f"content policy of the page: {csp}")
        check(page.locator("iframe, object, embed").count() == 0, "the page has a frame")
        check(page.locator("h1").count() == 1 and page.locator("h1").inner_text().strip().lower() == "public site", "main heading")
        check("coming soon" not in page.inner_text("main").lower(), "the \"Coming soon\" page is still served")
        text = page.inner_text("main")
        # The default texts of the home hero in both languages ("Summoners, Grand
        # Gaia awaits", "Invocateurs, Grand Gaia vous attend") are site content, shown in the preview of each language.
        for want in ("The site is online.", "BF_WEB_PUBLIC", "BF_WEB_LANG", "BF_WEB_BASE_URL", "BF_WEB_TRUSTED_PROXIES", "Indexing", "closed",
                     "What the site shows right now", "Visible gates", "Hidden gates", "Units", "Visible announcements", "Free pages",
                     "Rendered pages", "Battle animations", "Flush the site cache", "Site settings", "Server name", "Tagline",
                     "Discord link", "Source code", "Hero", "How to play", "disclaimer", "Default:", "/p/guide", "/p/terms",
                     "Open the site", "English texts", "French texts", "Summoners, Grand Gaia awaits", "Invocateurs, Grand Gaia vous attend"):
            check(want.lower() in text.lower(), f"page: missing text {want!r}")
        fields = page.locator("form[data-focus-first-error] input:not([type=hidden]), form[data-focus-first-error] textarea, form[data-focus-first-error] select").count()
        check(fields == 22, f"settings: {fields} fields")
        visible, hidden = number(stat(page, "Visible gates")), number(stat(page, "Hidden gates"))
        units, capture = number(stat(page, "Units")), number(stat(page, "Units to capture"))
        check(visible > 0 and hidden >= 0 and units > 1000 and capture > 0, f"what the site shows: {visible} gates, {hidden} hidden, {units} units, {capture} to capture")
        rows = page.locator("#title-caches-gates + .table-wrap tbody tr").count()
        check(hidden == 0 or rows == hidden, f"hidden gates: {rows} rows for {hidden}")
        note(f"the site shows {visible} gates, hides {hidden}; {units} units, {capture} to capture")
        # The public site says the same: its listed gates are the visible gates.
        _, gates = public("/gates")
        # The featured gates are the leaning columns of the top, the others the cards.
        listed = gates.count('class="gate-card') + gates.count('class="vs-link"')
        check(listed == visible, f"/gates lists {listed} gates, the admin counts {visible}")
        opens = page.locator("#preview a:has-text('Open')")
        if BASE_URL:
            hrefs = opens.evaluate_all("els => els.map(e => e.getAttribute('href'))")
            check(len(hrefs) == 14 and all(h.startswith(BASE_URL + "/") for h in hrefs) and f"{BASE_URL}/week" in hrefs and f"{BASE_URL}/units?lang=fr" in hrefs,
                  f"\"Open\" links: {hrefs}")
        else:
            check(opens.count() == 0 and "is not set" in text, "without a public address: paths, not links")
        shot(page, "page-1280")
        check(not console, f"console: {console[:3]}")
        # The language switch of the account bar: the page in French, then back in English.
        page.click(".account-btn")
        submit(page, "form[action='/lang'] button[name=lang][value=fr]")
        check(page.url.endswith("/public-site") and page.get_attribute("html", "lang") == "fr"
              and page.locator("h1").inner_text().strip().lower() == "site public"
              and "Site public" in page.locator("nav a[href='/public-site']").first.text_content()
              and "Ce que le site montre en ce moment" in page.inner_text("main"), f"language switch to French: {page.url}")
        page.click(".account-btn")
        submit(page, "form[action='/lang'] button[name=lang][value=en]")
        check(page.get_attribute("html", "lang") == "en" and page.locator("h1").inner_text().strip().lower() == "public site",
              f"language switch back to English: {page.url}")

        # 3. A rejection: nothing is written, the message is next to the field.
        page.fill("#site-discord-url-en", "ftp://example.org/discord")
        page.fill("#site-name-fr", "Écrit avec un refus")
        submit(page, "form[data-focus-first-error] button[value=save]")
        check(page.locator(".error-summary").count() == 1 and "nothing was written" in page.inner_text(".error-summary"), "rejection: error summary")
        field = page.locator("#site-discord-url-en")
        check(field.get_attribute("aria-invalid") == "true" and page.locator("#site-discord-url-en-err").is_visible()
              and "http:// or https://" in page.inner_text("#site-discord-url-en-err"), "rejection: message next to the field")
        described = (field.get_attribute("aria-describedby") or "").split()
        check("site-discord-url-en-err" in described, f"rejection: the field does not cite its error ({described})")
        check(page.evaluate("document.activeElement && document.activeElement.id") == "site-discord-url-en", "rejection: the field in error does not have the focus")
        gap = page.evaluate("""() => { const f = document.querySelector('#site-discord-url-en').getBoundingClientRect();
            const e = document.querySelector('#site-discord-url-en-err').getBoundingClientRect(); return Math.round(e.top - f.bottom); }""")
        check(0 <= gap <= 16, f"rejection: the message is {gap} px under the field")
        check(page.input_value("#site-name-fr") == "Écrit avec un refus", "rejection: the input is lost")
        shot(page, "rejected-1280", full=False)
        _, home_fr = public("/?lang=fr")
        check("Écrit avec un refus" not in home_fr, "rejection: the public site has changed")

        # 4. Preview: rendered, without writing.
        page.goto(ADMIN + "/public-site")
        page.evaluate("document.querySelectorAll('main details').forEach(d => { d.open = true; })")
        page.fill("#home-hero-en-title", "Hello again")
        page.fill("#home-hero-en", "The **towers** are open.\n\n<script>alert(1)</script>")
        submit(page, "form[data-focus-first-error] button[value=preview]:not(.visually-hidden)")
        check("#preview" in page.url and "not saved yet" in page.inner_text("#preview"), "preview: banner")
        rendered = page.inner_html("[data-preview=en] [data-preview-visual]")
        check("<strong>towers</strong>" in rendered and "<script" not in rendered and "&lt;script&gt;" in rendered, f"preview: rendering {rendered!r}")
        check("Hello again" in page.inner_text("[data-preview=en]"), "preview: typed title")
        shot(page, "preview-1280", full=False)
        _, home = public("/")
        check("Hello again" not in home, "preview: the public site has changed")

        # 5. A write, read back at once on the public site.
        page.goto(ADMIN + "/public-site")
        page.evaluate("document.querySelectorAll('main details').forEach(d => { d.open = true; })")
        page.fill("#site-name-en", NAME)
        page.fill("#site-tagline-fr", TAGLINE)
        page.fill("#site-discord-url-en", "https://discord.gg/example")
        start = time.perf_counter()
        submit(page, "form[data-focus-first-error] button[value=save]")
        check("done=settings" in page.url and "Settings saved" in page.inner_text(".alert-ok"), f"write: {page.url}")
        status, home = public("/")
        seen = round((time.perf_counter() - start) * 1000)
        check(status == 200 and NAME in home and "https://discord.gg/example" in home, "write: the public site does not serve the new name or the Discord link")
        _, home_fr = public("/?lang=fr")
        check(TAGLINE.replace("'", "&#39;") in home_fr or TAGLINE in home_fr, "write: the public site does not serve the French tagline")
        check("https://discord.gg/example" not in home_fr, "write: the English Discord link is served in French")
        note(f"write read back on the public site {seen} ms after the form was sent")
        report["measures"]["write_read_back_ms"] = seen
        check(page.input_value("#site-name-en") == NAME and page.locator("button[form=reset-default][value='site.name@en']").count() == 1,
              "write: the page does not show the saved value and its reset to the default")
        page.goto(ADMIN + "/audit-log")
        log = page.inner_text("main")
        check(log.count("texts.update") >= 3, f"audit log: {log.count('texts.update')} text write(s)")
        shot(page, "journal-1280", full=False)

        # 6. Flush the site cache.
        for path in ("/", "/week", "/gates", "/units", "/calendar"):
            public(path)
        page.goto(ADMIN + "/public-site")
        page.evaluate("document.querySelectorAll('main details').forEach(d => { d.open = true; })")
        cached = number(stat(page, "Rendered pages"))
        check(cached >= 5, f"render cache before: {cached} pages")
        submit(page, "form[action='/public-site/cache'] button[type=submit]")
        page.evaluate("document.querySelectorAll('main details').forEach(d => { d.open = true; })")
        check("done=cache" in page.url and "Site cache flushed" in page.inner_text(".alert-ok"), f"flush the cache: {page.url}")
        after = number(stat(page, "Rendered pages"))
        check(after == 0, f"render cache after: {after} pages")
        note(f"render cache: {cached} pages before, {after} after")
        page.goto(ADMIN + "/audit-log")
        check("public_site.cache.clear" in page.inner_text("main"), "audit log: the cache flush")

        # 7. Restore the default value, with confirmation.
        page.goto(ADMIN + "/public-site")
        page.evaluate("document.querySelectorAll('main details').forEach(d => { d.open = true; })")
        page.click("button[form=reset-default][value='site.name@en']")
        check("default value" in page.inner_text("dialog[open]").lower(), "reset to default: no confirmation")
        confirm(page)
        check("done=default" in page.url and "default value" in page.inner_text(".alert-ok").lower(), f"reset to default: {page.url}")
        _, home = public("/")
        check(NAME not in home, "reset to default: the public site still serves the old name")
        check(page.locator("button[form=reset-default][value='site.name@en']").count() == 0, "reset to default: the setting is still marked modified")

        # 8. Indexing.
        _, robots = public("/robots.txt")
        check("Disallow: /" in robots, f"robots.txt at the start: {robots!r}")
        page.evaluate("document.querySelectorAll('main details').forEach(d => { d.open = true; })")
        page.select_option("#site-indexing-en", "true")
        submit(page, "form[data-focus-first-error] button[value=save]")
        page.evaluate("document.querySelectorAll('main details').forEach(d => { d.open = true; })")
        _, robots = public("/robots.txt")
        check("Allow: /" in robots and "Disallow" not in robots, f"robots.txt, indexing open: {robots!r}")
        check("search engines can read the site" in page.inner_text("main"), "state: indexing open")
        shot(page, "indexation-1280", full=False)
        page.select_option("#site-indexing-en", "false")
        submit(page, "form[data-focus-first-error] button[value=save]")
        page.evaluate("document.querySelectorAll('main details').forEach(d => { d.open = true; })")
        _, robots = public("/robots.txt")
        check("Disallow: /" in robots, f"robots.txt, indexing closed again: {robots!r}")

        # 9. An "Open" link.
        if BASE_URL:
            with page.expect_navigation():
                page.click("#preview a[href$='/week']")
            check(page.url == f"{BASE_URL}/week" and page.locator("h1").inner_text().strip().lower() == "this week", f"\"Open\" link: {page.url}")
            page.go_back()

        # 10. Three screen sizes: scrolling, targets, screenshots; axe-core.
        state = ctx.storage_state()
        for (w, h, mobile, label) in [(1280, 900, False, "1280"), (768, 1024, False, "768"), (375, 812, True, "375")]:
            small = context(w, h, mobile, state)
            p = small.new_page()
            p.goto(ADMIN + "/public-site", wait_until="networkidle")
            p.evaluate("document.querySelectorAll('main details').forEach(d => { d.open = true; })")
            no_horizontal_scroll(p, f"page {label}")
            if mobile:
                tiny = small_targets(p)
                check(not tiny, f"page {label}: targets under 44 px: {tiny}")
            shot(p, f"page-finale-{label}")
            for anchor in ("settings", "preview"):
                p.locator(f"#{anchor}").scroll_into_view_if_needed()
                shot(p, f"{anchor}-{label}", full=False)
            # The rejection fits in the width too.
            p.fill("#site-source-url-fr", "javascript:alert(1)")
            submit(p, "form[data-focus-first-error] button[value=save]")
            check(p.locator("#site-source-url-fr-err").is_visible(), f"rejection {label}: message missing")
            no_horizontal_scroll(p, f"rejection {label}")
            shot(p, f"rejected-{label}", full=False)
            small.close()
        for (w, h, mobile, label) in [(1280, 900, False, "1280"), (375, 812, True, "375")]:
            small = context(w, h, mobile, state, bypass=True)
            p = small.new_page()
            p.goto(ADMIN + "/public-site", wait_until="networkidle")
            p.evaluate("document.querySelectorAll('main details').forEach(d => { d.open = true; })")
            axe(p, f"page {label}")
            p.fill("#site-source-url-fr", "javascript:alert(1)")
            # French site text, typed in the French field.
            p.fill("#home-howto-fr", "1. Une étape\n2. Une **autre**")
            submit(p, "form[data-focus-first-error] button[value=save]")
            axe(p, f"rejection {label}")
            p.goto(ADMIN + "/public-site")
            p.evaluate("document.querySelectorAll('main details').forEach(d => { d.open = true; })")
            p.fill("#home-howto-fr", "1. Une étape\n2. Une **autre**")
            submit(p, "form[data-focus-first-error] button[value=preview]:not(.visually-hidden)")
            axe(p, f"preview {label}")
            small.close()
        browser.close()

    with open(os.path.join(OUT, f"{PREFIX}report.json"), "w", encoding="utf-8") as f:
        json.dump(report, f, ensure_ascii=False, indent=1)
    print(f"{len(report['pages'])} screenshots, {len(failures)} failure(s)", flush=True)
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
