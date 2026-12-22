"""Browser test of the bounties: the public page /bounty, its switch and the management of
bounties in the admin (docs/web/public-site.md), Playwright in a container.

Run by scripts/web-e2e.sh (BF_E2E_SCRIPT=docker/e2e/bounties.py, BF_E2E_FILES for the example to
import) in the pinned Playwright image, on the Docker network of a fresh stack ("admin"
account never logged in, public site on). A local TCP relay presents the admin to the
browser as an SSH tunnel (127.0.0.1:9091), like docker/e2e/w12_admin.py.

Flow (real test):
  1. fresh stack: /bounty and its lists answer like an unknown path of the game port,
     no page of the site leads to it;
  2. login, forced change; the menu leads to "Bounties"; the language switch to French and
     back; the empty list;
  3. import of the example shipped with the server: rejection of an invalid document, dry-run
     check (nothing is written), application; the list by category;
  4. the page stays off as long as the switch of "Public site" does not open it; open,
     it is served from the next request and the navigation links it;
  5. the public page at 375, 768 and 1280 px, in English and in French: titles, counters,
     gauge of the states, anchor of a bounty, plain-text list, "how to send", no
     form, no request refused by the content policy, silent console, no horizontal
     scrolling, 44 px targets on the phone, axe-core without violation; the same
     page without JavaScript; ETag and 304; its weight;
  6. the automatic section: its own switch; a file the game asks for and the server does
     not have enters the text list, a path that does not have the shape of a game file
     does not;
  7. a bounty written through the form: rejection next to the field, preview, creation; state
     change, order, edit, deletion with confirmation: the site follows each time;
     the log keeps each write;
  8. export: the re-imported document changes nothing;
  9. the admin at 375, 768 and 1280 px: scrolling, axe-core;
 10. the switch off: the page leaves the site and the navigation.

Variables: BF_E2E_HOST, BF_E2E_ADMIN_PASSWORD, BF_E2E_NEW_PASSWORD, BF_E2E_PREFIX (bounties-),
BF_E2E_OUT (/out), BF_E2E_BASE_URL (the stack's value of BF_WEB_BASE_URL). Exit code 0
if everything passes.

BF_E2E_ONLY=public runs step 5 alone, read-only, on a stack whose page is already on (no admin,
no password needed): the bounties expected are those of the document BF_E2E_EXPECT (a path under
/e2e, sent with BF_E2E_FILES; default the shipped example), the automatic section is expected
when BF_E2E_AUTO=true.
"""
import json
import os
import socket
import sys
import threading
import time
import urllib.error
import urllib.parse
import urllib.request

from playwright.sync_api import sync_playwright

HOST = os.environ.get("BF_E2E_HOST", "bfserver")
GAME = f"http://{HOST}:8080"
ADMIN = "http://127.0.0.1:9091"
INITIAL = os.environ.get("BF_E2E_ADMIN_PASSWORD", "")
NEW_PASSWORD = os.environ.get("BF_E2E_NEW_PASSWORD", "Browser test of the bounties page")
PREFIX = os.environ.get("BF_E2E_PREFIX", "bounties-")
OUT = os.environ.get("BF_E2E_OUT", "/out")
BASE_URL = os.environ.get("BF_E2E_BASE_URL", "").rstrip("/")
AXE = "/vendor/axe.min.js"
EXAMPLE = "/e2e/docs/web/examples/bounties.json"
ONLY = os.environ.get("BF_E2E_ONLY", "")
EXPECT = os.environ.get("BF_E2E_EXPECT", "") or EXAMPLE
AUTO = os.environ.get("BF_E2E_AUTO", "") == "true"
MAX_PAGE_GZIP = 60 << 10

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


def small_targets(page, selector):
    """The controls under 44 px high."""
    return page.evaluate("""sel => [...document.querySelectorAll(sel)]
        .filter(e => e.getClientRects().length && getComputedStyle(e).visibility !== 'hidden' && !e.closest('.visually-hidden') && !e.classList.contains('visually-hidden'))
        .map(e => ({what: (e.textContent.trim() || e.name || e.id).slice(0, 32), h: Math.round(e.getBoundingClientRect().height)}))
        .filter(e => e.h < 44)""", selector)


PUBLIC_TARGETS = "main a, .site-nav a, .lang-switch a"


def confirm(page):
    page.wait_for_selector("dialog[open] #confirm-ok", timeout=5000)
    with page.expect_navigation():
        page.click("dialog[open] #confirm-ok")


def submit(page, selector):
    with page.expect_navigation():
        page.click(selector)


def reauth(page):
    """Sensitive mode: if the password is asked again (more than ten minutes since it was
    typed), give it, then send the kept form; true: the form was not kept, and the action must be
    done again."""
    if "/reauth" not in page.url:
        return False
    note("sensitive mode: password asked again")
    page.fill("#password", NEW_PASSWORD)
    submit(page, "form[action='/reauth'] button[type=submit]")
    # The form was kept: "Here is what you were about to do", sent with one click.
    if "/reauth/resume" in page.url:
        page.click("button[name=op][value=send]")
        page.wait_for_load_state("domcontentloaded")
        return False
    return True


def public(path, headers=None):
    """A response of the game port, read as a visitor: status, headers, body."""
    req = urllib.request.Request(GAME + path, headers=headers or {})
    try:
        with urllib.request.urlopen(req, timeout=10) as r:
            return r.status, r.headers, r.read()
    except urllib.error.HTTPError as err:
        return err.code, err.headers, err.read()


def text(path):
    status, _, body = public(path)
    return status, body.decode("utf-8", "replace")


def public_page(context, codes, states, listed, auto=False):
    """Step 5: the public page with the given bounties (codes in page order, count by state, a
    bounty whose list has more than twelve lines); auto: the automatic section is on."""
    status, headers, raw = public("/bounty", {"Accept-Encoding": "gzip"})
    weight = len(raw)
    report["measures"]["bounty_gzip_bytes"] = weight
    check(headers.get("Content-Encoding") == "gzip" and weight <= MAX_PAGE_GZIP, f"/bounty: {weight} compressed bytes (budget {MAX_PAGE_GZIP})")
    note(f"/bounty with the example: {weight} compressed bytes")
    etag = headers.get("ETag", "")
    status304, _, _ = public("/bounty", {"If-None-Match": etag})
    check(etag.startswith('W/"') and status304 == 304, f"ETag {etag!r}, If-None-Match: {status304}")
    check(headers.get("Cache-Control") == "public, max-age=60" and headers.get("Set-Cookie") is None
          and "default-src 'none'" in headers.get("Content-Security-Policy", ""), "/bounty: headers")
    status, list_headers, list_body = public(f"/bounty/lists/{listed['code'].lower()}.txt")
    check(status == 200 and list_headers.get("Content-Type") == "text/plain; charset=utf-8"
          and list_body.decode("utf-8").split("\n")[:-1] == listed["list"], f"text list of {listed['code']}: {status}")
    status, _, _ = public("/bounty/lists/nope-1.txt")
    check(status == 404, f"unknown list: {status}")

    for (w, h, mobile, label) in [(1280, 900, False, "1280"), (768, 1024, False, "768"), (375, 812, True, "375")]:
        for lang, suffix in (("en", ""), ("fr", "?lang=fr")):
            pctx = context(w, h, mobile)
            p = pctx.new_page()
            errors, refused = [], []
            p.on("console", lambda m, errors=errors: errors.append(m.text) if m.type == "error" and "Cross-Origin-Opener-Policy" not in m.text else None)
            p.on("pageerror", lambda e, errors=errors: errors.append(str(e)))
            p.on("requestfailed", lambda r, refused=refused: refused.append(r.url))
            resp = p.goto(GAME + "/bounty" + suffix, wait_until="networkidle")
            name = f"/bounty {lang} {label}"
            check(resp.status == 200, f"{name}: status {resp.status}")
            check(p.locator("h1").count() == 1 and p.locator("h1").inner_text().strip().lower() == ("bounty hunting" if lang == "en" else "avis de recherche"),
                  f"{name}: main title")
            check(p.get_attribute("html", "lang") == lang, f"{name}: language of the page")
            check(p.locator(".bounty-card").count() == len(codes), f"{name}: {p.locator('.bounty-card').count()} bounties")
            for state, n in states.items():
                check(p.locator(f".bounty-card.is-{state}").count() == n, f"{name}: bounties in state {state}")
            check(p.locator(".rate-split .seg").count() == sum(1 for n in states.values() if n), f"{name}: parts of the gauge")
            check(p.locator("main form, main input, main textarea, main button").count() == 0, f"{name}: a form on the page")
            check(p.locator("#send").count() == 1 and p.locator("#have").count() == 1 and p.locator("#auto").count() == (1 if auto else 0), f"{name}: sections")
            send = p.inner_text("#send")
            check(("login" in send) if lang == "en" else ("identifiant de connexion" in send), f"{name}: \"how to send\" does not mention the login details")
            no_horizontal_scroll(p, name)
            if mobile:
                tiny = small_targets(p, PUBLIC_TARGETS)
                check(not tiny, f"{name}: targets under 44 px: {tiny}")
            current = p.locator(".site-nav a[aria-current=page]")
            check(current.count() == 1 and current.get_attribute("href").startswith("/bounty"), f"{name}: current menu entry")
            shown = p.locator(".site-nav li >> visible=true").count()
            if w >= 900:
                # Header of large screens: every entry, including the page's, on one row.
                rows = p.evaluate("() => new Set([...document.querySelectorAll('.site-nav li')].map(l => Math.round(l.getBoundingClientRect().top))).size")
                check(current.is_visible() and shown == 7 and rows == 1, f"{name}: {shown} entries in the header, on {rows} row(s)")
            else:
                # Tab bar: five entries within thumb reach; the page is reached through the footer.
                check(not current.is_visible() and shown == 5, f"{name}: {shown} entries in the tab bar")
                check(p.locator(".site-footer a[href^='/bounty']").count() == 1, f"{name}: the footer does not link the page")
            # Every internal link keeps the language.
            hrefs = p.eval_on_selector_all("main a[href^='/'], .site-nav a, .site-footer a[href^='/']", "els => els.map(e => e.getAttribute('href'))")
            lost = [x for x in hrefs if lang == "fr" and "lang=fr" not in x and not x.startswith("/bounty/lists/")]
            check(not lost, f"{name}: links that lose the language: {lost[:4]}")
            shot(p, f"public-{lang}-{label}")
            # The anchor of a bounty: the targeted card is highlighted, without going under the header.
            anchor = codes[1].lower()
            p.goto(GAME + "/bounty" + suffix + "#" + anchor, wait_until="networkidle")
            top = p.evaluate("id => Math.round(document.getElementById(id).getBoundingClientRect().top)", anchor)
            targeted = p.evaluate("id => document.getElementById(id).matches(':target')", anchor)
            check(targeted and 0 <= top <= 200, f"{name}: anchor #{anchor} at {top} px from the top")
            shot(p, f"public-{lang}-{label}-anchor", full=False)
            check(not errors, f"{name}: console {errors[:3]}")
            check(not refused, f"{name}: refused requests {refused[:3]}")
            pctx.close()

    # axe-core, English and French, large screen and phone.
    for (w, h, mobile, label) in [(1280, 900, False, "1280"), (375, 812, True, "375")]:
        for lang, suffix in (("en", ""), ("fr", "?lang=fr")):
            actx = context(w, h, mobile, bypass=True)
            p = actx.new_page()
            p.goto(GAME + "/bounty" + suffix, wait_until="networkidle")
            axe(p, f"/bounty {lang} {label}")
            actx.close()

    # Without JavaScript: the same page.
    nctx = context(1280, 900, js=False)
    p = nctx.new_page()
    p.goto(GAME + "/bounty")
    check(p.locator(".bounty-card").count() == len(codes) and p.locator("#send").count() == 1, "without JavaScript: the page is not whole")
    with p.expect_navigation():
        p.click(f".bounty-card a.more-link[href='/bounty/lists/{listed['code'].lower()}.txt']")
    check(listed["list"][0] in p.content(), "without JavaScript: the text list does not open")
    nctx.close()


def expected(path):
    """The codes in page order, the count by state and a bounty with a long list, of a document."""
    with open(path, encoding="utf-8") as f:
        doc = json.load(f)
    order = {c: i for i, c in enumerate(("battles", "ai", "raids", "modes", "units", "effects", "art", "story", "tables", "other"))}
    notices = sorted(doc["bounties"], key=lambda b: order.get(b["category"], 99))
    codes = [b["code"] for b in notices]
    states = {s: sum(1 for b in notices if b["state"] == s) for s in ("wanted", "partial", "found")}
    return codes, states, next(b for b in notices if len(b.get("list", [])) > 12)


def public_only():
    """Step 5 alone, on a stack whose page is on."""
    codes, states, listed = expected(EXPECT)
    with sync_playwright() as pw:
        browser = pw.chromium.launch()

        def context(width, height, mobile=False, state=None, bypass=False, js=True):
            return browser.new_context(viewport={"width": width, "height": height}, device_scale_factor=2 if mobile else 1,
                                       is_mobile=mobile, has_touch=mobile, bypass_csp=bypass, locale="fr-FR",
                                       timezone_id="Europe/Paris", storage_state=state, java_script_enabled=js)
        public_page(context, codes, states, listed, AUTO)
        browser.close()
    with open(os.path.join(OUT, f"{PREFIX}report.json"), "w", encoding="utf-8") as f:
        json.dump(report, f, ensure_ascii=False, indent=1)
    print(f"{len(report['pages'])} captures, {len(failures)} failure(s)", flush=True)
    return 1 if failures else 0


def main():
    os.makedirs(OUT, exist_ok=True)
    if ONLY == "public":
        return public_only()
    relay(9091, HOST, 9091)
    with open(EXAMPLE, encoding="utf-8") as f:
        example = json.load(f)
    codes = [b["code"] for b in example["bounties"]]
    states = {s: sum(1 for b in example["bounties"] if b["state"] == s) for s in ("wanted", "partial", "found")}
    listed = next(b for b in example["bounties"] if len(b.get("list", [])) > 12)

    # 1. Fresh stack: the page does not exist. Its response is that of an unknown path of the game port.
    unknown_status, unknown_headers, unknown_body = public("/no-such-path-on-the-site")
    for path in ("/bounty", "/bounty/lists/combat-1.txt", "/bounty/lists/auto-files.txt"):
        status, headers, body = public(path)
        check(status == unknown_status == 404 and body == unknown_body and headers.get("Content-Type") == unknown_headers.get("Content-Type")
              and "Content-Security-Policy" not in headers,
              f"fresh stack: {path} answers {status} ({headers.get('Content-Type')}), an unknown path {unknown_status} ({unknown_headers.get('Content-Type')})")
    status, home = text("/")
    check(status == 200 and "/bounty" not in home and "Bounty" not in home, "fresh stack: the home page links the bounties page")

    with sync_playwright() as pw:
        browser = pw.chromium.launch()

        def context(width, height, mobile=False, state=None, bypass=False, js=True):
            return browser.new_context(viewport={"width": width, "height": height}, device_scale_factor=2 if mobile else 1,
                                       is_mobile=mobile, has_touch=mobile, bypass_csp=bypass, locale="fr-FR",
                                       timezone_id="Europe/Paris", storage_state=state, java_script_enabled=js)

        # 2. Login, forced change; the menu; the language switch; the empty list.
        ctx = context(1280, 900)
        page = ctx.new_page()
        console = []
        page.on("console", lambda m: console.append(m.text) if m.type == "error" and "Cross-Origin-Opener-Policy" not in m.text
                and "status of 422" not in m.text else None)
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
            note("stack already used: login with the flow's password")
            page.fill("#login", "admin")
            page.fill("#password", NEW_PASSWORD)
            submit(page, "button[type=submit]")
            page.goto(ADMIN + "/")
        link = page.locator("nav a[href='/bounties']").first
        check(link.count() == 1 and "Bounties" in link.text_content(), "menu: entry \"Bounties\"")
        response = page.goto(ADMIN + "/bounties", wait_until="networkidle")
        check(response.status == 200 and page.locator("h1").inner_text().strip().lower() == "bounties", "list: main title")
        # The language switch of the account bar: the same page in French, then back to English.
        page.click(".account-btn")
        submit(page, "form[action='/lang'] button[name=lang][value=fr]")
        check(page.url.split("?")[0].endswith("/bounties") and page.get_attribute("html", "lang") == "fr"
              and page.locator("h1").inner_text().strip().lower() == "avis de recherche" and "page coupée" in page.inner_text("main"),
              f"language switch: the list is not in French ({page.url})")
        shot(page, "admin-empty-fr-1280", full=False)
        page.click(".account-btn")
        submit(page, "form[action='/lang'] button[name=lang][value=en]")
        check(page.get_attribute("html", "lang") == "en" and page.locator("h1").inner_text().strip().lower() == "bounties",
              "language switch: the list does not come back in English")
        main_text = page.inner_text("main")
        for want in ("page off", "No bounties", "Nobody sees this board yet", "Texts of the page", "Settings of the page", "Export"):
            check(want.lower() in main_text.lower(), f"empty list: text missing {want!r}")
        shot(page, "admin-empty-1280")

        # 3. Import of the example: a rejection, the dry-run check, the application.
        page.goto(ADMIN + "/bounties/import")
        page.fill("#import-text", '{"format":"bf-bounties","version":1,"bounties":[{"code":"x","category":"nope"}]}')
        submit(page, "form[action='/bounties/import'] button[type=submit]")
        check(page.locator(".error-summary").count() == 1 and "nothing was written" in page.inner_text(".error-summary")
              and "Unknown category" in page.inner_text(".error-summary"), "import rejected: error summary")
        shot(page, "admin-import-rejected-1280", full=False)
        page.goto(ADMIN + "/bounties/import?new=1")
        page.set_input_files("#import-file", EXAMPLE)
        submit(page, "form[action='/bounties/import'] button[type=submit]")
        plan = page.inner_text("main")
        check(f"{len(codes)} created, 0 replaced, 0 unchanged" in plan and all(c in plan for c in codes), f"check: unexpected plan\n{plan[:400]}")
        page2 = ctx.new_page()
        page2.goto(ADMIN + "/bounties")
        check("No bounties" in page2.inner_text("main"), "the check wrote")
        page2.close()
        shot(page, "admin-import-plan-1280")
        submit(page, "form[action='/bounties/import/apply'] button[type=submit]")
        if reauth(page):
            submit(page, "form[action='/bounties/import/apply'] button[type=submit]")
        check("done=import" in page.url and "The import is applied" in page.inner_text("main"), f"application of the import: {page.url}")
        rows = page.locator("main .bo-card").count()
        check(rows == len(codes), f"list after the import: {rows} bounties for {len(codes)}")
        for state, n in states.items():
            check(str(n) in page.inner_text(f"main a[href='/bounties?state={state}']"), f"list after the import: tab {state}")
        shot(page, "admin-list-1280")

        # 4. The page stays off; the switch of "Public site" opens it.
        status, _, _ = public("/bounty")
        check(status == 404, f"before the switch: /bounty answers {status}")
        page.goto(ADMIN + "/public-site")
        page.evaluate("document.querySelectorAll('main details').forEach(d => { d.open = true; })")
        check("does not exist" in page.inner_text("main") and page.locator("#bounty-enabled-en").count() == 1
              and page.locator("#bounty-auto-en").count() == 1, "Public site: the two switches")
        page.select_option("#bounty-enabled-en", "true")
        start = time.perf_counter()
        submit(page, "form[data-focus-first-error] button[value=save]")
        page.evaluate("document.querySelectorAll('main details').forEach(d => { d.open = true; })")
        status, body = text("/bounty")
        seen = round((time.perf_counter() - start) * 1000)
        check(status == 200 and body.count('class="bounty-card ') == len(codes), f"after the switch: /bounty answers {status}")
        report["measures"]["switch_reread_ms"] = seen
        note(f"page served {seen} ms after the switch was sent")
        check("is served and linked" in page.inner_text("main") and f"{len(codes)} bounties" in page.inner_text("main"), "Public site: state of the bounties page")
        shot(page, "admin-site-public-1280", full=False)
        status, home = text("/")
        check('href="/bounty"' in home and "Bounty hunting" in home, "the home page does not link the bounties page")
        status, home_fr = text("/?lang=fr")
        check('href="/bounty?lang=fr"' in home_fr and "Avis de recherche" in home_fr, "the French home page does not link the bounties page")
        check(not console, f"admin console: {console[:3]}")

        # 5. The public page.
        public_page(context, codes, states, listed)

        # 6. The automatic section.
        page.goto(ADMIN + "/public-site")
        page.evaluate("document.querySelectorAll('main details').forEach(d => { d.open = true; })")
        page.select_option("#bounty-auto-en", "true")
        submit(page, "form[data-focus-first-error] button[value=save]")
        status, body = text("/bounty")
        check('id="auto"' in body and "What the server knows it lacks" in body, "automatic section: missing after its switch")
        # A file the game asks for and the server does not have; a path that does not have the shape of a game file.
        missing = "/content/unit/img/unit_ills_thum_999999997.png"
        public(missing)
        public("/content/" + urllib.parse.quote("<b>visit http://evil.example</b>") + ".png")
        page.goto(ADMIN + "/public-site")
        page.evaluate("document.querySelectorAll('main details').forEach(d => { d.open = true; })")
        submit(page, "form[action='/public-site/cache'] button[type=submit]")
        status, body = text("/bounty")
        check('href="/bounty/lists/auto-files.txt"' in body and "evil.example" not in body and "unit_ills_thum_999999997" not in body,
              "automatic section: the list of requested files is not linked, or a path entered the page")
        status, files = text("/bounty/lists/auto-files.txt")
        check(status == 200 and missing in files.split("\n") and "evil" not in files and "<" not in files, f"auto-files.txt: {status}\n{files[:300]}")
        for name in ("auto-missions", "auto-units"):
            status, lines = text(f"/bounty/lists/{name}.txt")
            check(status in (200, 404), f"{name}.txt: {status}")
            if status == 200:
                note(f"{name}.txt: {lines.count(chr(10)) - 1} line(s)")
        actx = context(1280, 900, bypass=True)
        p = actx.new_page()
        p.goto(GAME + "/bounty", wait_until="networkidle")
        tiles = p.locator("#auto .stat").count()
        check(tiles == 3, f"automatic section: {tiles} tile(s)")
        note("automatic section: " + " | ".join(t.replace("\n", " ") for t in p.locator("#auto .stat").all_inner_texts()))
        no_horizontal_scroll(p, "/bounty with the automatic section")
        p.locator("#auto").scroll_into_view_if_needed()
        shot(p, "public-auto-1280", full=False)
        axe(p, "/bounty with the automatic section 1280")
        actx.close()
        mctx = context(375, 812, True, bypass=True)
        p = mctx.new_page()
        p.goto(GAME + "/bounty?lang=fr", wait_until="networkidle")
        no_horizontal_scroll(p, "/bounty fr with the automatic section 375")
        tiny = small_targets(p, PUBLIC_TARGETS)
        check(not tiny, f"/bounty fr with the automatic section 375: targets under 44 px: {tiny}")
        p.locator("#auto").scroll_into_view_if_needed()
        shot(p, "public-auto-fr-375", full=False)
        axe(p, "/bounty fr with the automatic section 375")
        mctx.close()

        # 7. A bounty through the form: rejection, preview, creation; state, order, edit, deletion.
        page.goto(ADMIN + "/bounties/new")
        page.eval_on_selector("#code", "el => { el.closest('details').open = true; }")  # expert settings
        page.fill("#code", codes[0])  # already taken: the rejection comes from the server
        page.fill("#title-en", "A notice written by the browser test")
        page.fill("#what-en", "A **test** notice.\n\n<script>alert(1)</script>")
        submit(page, "form[data-focus-first-error] button[value=save]")
        check(page.locator(".error-summary").count() == 1 and "nothing was written" in page.inner_text(".error-summary"), "form rejected: error summary")
        field = page.locator("#code")
        check(field.get_attribute("aria-invalid") == "true" and page.locator("#code-err").is_visible()
              and "code-err" in (field.get_attribute("aria-describedby") or ""), "form rejected: message tied to the field")
        check(page.evaluate("document.activeElement && document.activeElement.id") == "code", "form rejected: the field in error does not have the focus")
        check(page.input_value("#title-en") == "A notice written by the browser test", "form rejected: the input is lost")
        shot(page, "admin-bounty-rejected-1280", full=False)
        page.fill("#code", "test-1")
        page.fill("#link-url-1", "javascript:alert(1)")
        submit(page, "form[data-focus-first-error] button[value=save]")
        check(page.locator("#link-url-1-err").is_visible() and page.locator("#link-url-1").get_attribute("aria-invalid") == "true",
              "form rejected: the dangerous link is not rejected")
        page.fill("#link-url-1", "https://example.org/source")
        page.fill("#link-label-1", "An example source")
        page.select_option("#section", "other")
        page.fill("#list", "first line\nsecond line")
        submit(page, "form[data-focus-first-error] button[value=preview]:not(.visually-hidden)")
        rendered = page.inner_html("[data-preview=en]")
        check("#preview" in page.url and "<strong>test</strong>" in rendered and "<script" not in rendered and "&lt;script&gt;" in rendered,
              "preview: rendering of the restricted Markdown")
        check("TEST-1" in page.inner_text("[data-preview=fr]"), "preview: the id is put in capitals")
        shot(page, "admin-bounty-preview-1280")
        status, body = text("/bounty")
        check("written by the browser test" not in body, "the preview wrote")
        submit(page, "form[data-focus-first-error] button[value=save]")
        check("done=created" in page.url, f"creation: {page.url}")
        status, body = text("/bounty")
        check('id="test-1"' in body and "A <strong>test</strong> notice." in body and "<script>alert" not in body and 'id="cat-other"' in body,
              "creation: the site does not serve the new bounty")
        status, lines = text("/bounty/lists/test-1.txt")
        check(status == 200 and lines == "first line\nsecond line\n", f"creation: text list {status} {lines!r}")
        # State.
        page.goto(ADMIN + "/bounties")
        with page.expect_navigation():
            page.locator(".bo-card:has-text('TEST-1') button[name=state][value=found]").click()
        check("done=state" in page.url, f"state: {page.url}")
        status, body = text("/bounty")
        check('class="bounty-card is-found" id="test-1"' in body, "state: the site does not follow")
        # Order: the second combat bounty moves first.
        first, second = codes[0], codes[1]
        check(body.index(f'id="{first.lower()}"') < body.index(f'id="{second.lower()}"'), "unexpected starting order")
        row = page.locator(f".bo-card:has-text('{second},')")
        with page.expect_navigation():
            row.locator("button[name=direction][value=up]").click()
        check("done=order" in page.url, f"order: {page.url}")
        status, body = text("/bounty")
        check(body.index(f'id="{second.lower()}"') < body.index(f'id="{first.lower()}"'), "order: the site does not follow")
        check(page.locator(f".bo-card:has-text('{second},') button[value=up]").is_disabled(), "order: the first of the category can still move up")
        # Edit.
        page.locator(".bo-card:has-text('TEST-1') h3 a").click()
        page.wait_for_url("**/bounties/*")
        check(page.input_value("#code") == "TEST-1" and page.input_value("#list") == "first line\nsecond line", "edit: the form does not take back the bounty")
        # French player content, on purpose: the French texts of the bounty.
        page.evaluate("document.querySelectorAll('.gc-main details').forEach(d => { d.open = true; })")
        page.fill("#title-fr", "Un avis écrit par l'essai navigateur")
        page.fill("#found-fr", "Tout, grâce à l'essai.")
        submit(page, "form[data-focus-first-error] button[value=save]")
        check("done=modified" in page.url, f"edit: {page.url}")
        status, body_fr = text("/bounty?lang=fr")
        check("Un avis écrit par l&#39;essai navigateur" in body_fr and "Tout, grâce à l&#39;essai." in body_fr, "edit: the site does not follow")
        shot(page, "admin-bounty-1280")
        # Deletion, with its confirmation.
        page.click("form[action$='/delete'] button[type=submit]")
        check("deleted" in page.inner_text("dialog[open]").lower(), "deletion: no confirmation")
        shot(page, "admin-bounty-suppression-1280", full=False)
        confirm(page)
        if reauth(page):
            page.click("form[action$='/delete'] button[type=submit]")
            confirm(page)
        check("done=deleted" in page.url, f"deletion: {page.url}")
        status, body = text("/bounty")
        check('id="test-1"' not in body, "deletion: the site still serves the bounty")
        status, _, _ = public("/bounty/lists/test-1.txt")
        check(status == 404, f"deletion: the list answers {status}")
        page.goto(ADMIN + "/audit-log")
        log = page.inner_text("main")
        for action in ("bounties.import", "bounties.create", "bounties.state", "bounties.order", "bounties.update", "bounties.delete", "texts.update"):
            check(action in log, f"log: {action} missing")
        shot(page, "admin-journal-1280", full=False)

        # 8. Export: the re-imported document only changes the order the test set.
        exported = page.evaluate("""async () => { const r = await fetch('/bounties/export'); return {status: r.status, type: r.headers.get('content-type'),
            disposition: r.headers.get('content-disposition'), text: await r.text()}; }""")
        doc = json.loads(exported["text"])
        check(exported["status"] == 200 and "application/json" in exported["type"] and "attachment" in exported["disposition"]
              and doc["format"] == "bf-bounties" and len(doc["bounties"]) == len(codes), "export: unexpected document")
        page.goto(ADMIN + "/bounties/import?new=1")
        page.fill("#import-text", exported["text"])
        submit(page, "form[action='/bounties/import'] button[type=submit]")
        check(f"0 created, 0 replaced, {len(codes)} unchanged" in page.inner_text("main") and "Nothing to write" in page.inner_text("main"),
              "re-imported export: it changes the database")
        # The original example, as a replacement: it restores the order of the file.
        page.goto(ADMIN + "/bounties/import?new=1")
        page.set_input_files("#import-file", EXAMPLE)
        page.check("input[name=replace]")
        submit(page, "form[action='/bounties/import'] button[type=submit]")
        check("the page order changes" in page.inner_text("main"), "import of the example: the plan does not say the order changes")
        submit(page, "form[action='/bounties/import/apply'] button[type=submit]")
        if reauth(page):
            submit(page, "form[action='/bounties/import/apply'] button[type=submit]")
        status, body = text("/bounty")
        check(body.index(f'id="{first.lower()}"') < body.index(f'id="{second.lower()}"'), "import of the example: the order of the file is not restored")

        # 9. The admin at three sizes: scrolling, targets, axe-core.
        state = ctx.storage_state()
        edit_href = page.goto(ADMIN + "/bounties") and page.locator("main .bo-card h3 a").first.get_attribute("href")
        for (w, h, mobile, label) in [(1280, 900, False, "1280"), (768, 1024, False, "768"), (375, 812, True, "375")]:
            small = context(w, h, mobile, state)
            p = small.new_page()
            for path, name in (("/bounties", "list"), (edit_href, "bounty"), ("/bounties/import?new=1", "import"), ("/public-site", "site-public")):
                p.goto(ADMIN + path, wait_until="networkidle")
                no_horizontal_scroll(p, f"admin {name} {label}")
                if mobile and name == "bounty":
                    # Measurement, without a verdict: the height of the form's buttons on the phone (the
                    # small buttons of the lists are 40 px on touch, by rule of the design system).
                    coarse = p.evaluate("matchMedia('(pointer: coarse)').matches")
                    heights = p.evaluate("""() => [...document.querySelectorAll('main .btn:not(.btn-sm):not(.btn-link):not(.visually-hidden)')]
                        .filter(e => e.getClientRects().length).map(e => Math.round(e.getBoundingClientRect().height))""")
                    note(f"admin {name} {label}: coarse pointer {coarse}, button heights {sorted(set(heights))}")
                if name != "site-public":
                    shot(p, f"admin-{name}-{label}")
            small.close()
        for (w, h, mobile, label) in [(1280, 900, False, "1280"), (375, 812, True, "375")]:
            small = context(w, h, mobile, state, bypass=True)
            p = small.new_page()
            for path, name in (("/bounties", "list"), (edit_href, "bounty"), ("/bounties/new", "new bounty"), ("/bounties/import?new=1", "import"),
                               ("/public-site", "site-public")):
                p.goto(ADMIN + path, wait_until="networkidle")
                axe(p, f"admin {name} {label}")
            # The rejected form, the preview, the plan of an import.
            p.goto(ADMIN + "/bounties/new")
            p.eval_on_selector("#code", "el => { el.closest('details').open = true; }")
            p.fill("#code", codes[0])  # already taken
            p.eval_on_selector("#title-fr", "el => { const d = el.closest('details'); if (d) d.open = true; }")
            p.fill("#title-fr", "Un titre")
            submit(p, "form[data-focus-first-error] button[value=save]")
            axe(p, f"admin bounty rejected {label}")
            p.goto(ADMIN + edit_href)
            submit(p, "form[data-focus-first-error] button[value=preview]:not(.visually-hidden)")
            axe(p, f"admin preview {label}")
            p.goto(ADMIN + "/bounties/import?new=1")
            p.fill("#import-text", json.dumps({"format": "bf-bounties", "version": 1, "bounties": example["bounties"][:2] + [
                {"code": "NEW-1", "category": "other", "state": "wanted", "priority": "low", "en": {"title": "A new one"}}]}))
            submit(p, "form[action='/bounties/import'] button[type=submit]")
            check("1 created" in p.inner_text("main"), f"plan of an import {label}: {p.inner_text('main')[:200]}")
            axe(p, f"admin import plan {label}")
            no_horizontal_scroll(p, f"admin import plan {label}")
            if label == "375":
                shot(p, "admin-import-plan-375")
            small.close()

        # 10. The switch off: the page leaves the site.
        page.goto(ADMIN + "/public-site")
        page.evaluate("document.querySelectorAll('main details').forEach(d => { d.open = true; })")
        page.select_option("#bounty-enabled-en", "false")
        submit(page, "form[data-focus-first-error] button[value=save]")
        for path in ("/bounty", f"/bounty/lists/{listed['code'].lower()}.txt", "/bounty/lists/auto-files.txt"):
            status, headers, body = public(path)
            check(status == 404 and body == unknown_body, f"switch off: {path} answers {status}")
        status, home = text("/")
        check("/bounty" not in home, "switch off: the home page still links the page")
        page.goto(ADMIN + "/bounties")
        check("page off" in page.inner_text("main") and page.locator("main .bo-card").count() == len(codes),
              "switch off: the bounties are no longer in the admin")
        browser.close()

    with open(os.path.join(OUT, f"{PREFIX}report.json"), "w", encoding="utf-8") as f:
        json.dump(report, f, ensure_ascii=False, indent=1)
    print(f"{len(report['pages'])} captures, {len(failures)} failure(s)", flush=True)
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
