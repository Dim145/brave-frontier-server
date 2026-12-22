"""Browser test of batch B2 (shop, admin), Playwright in a container.

Run by scripts/web-e2e.sh (BF_E2E_SCRIPT=docker/e2e/b2.py) in the pinned Playwright
image, on the Docker network of a fresh stack ("admin" account never logged in, empty
overlay) where two test players exist (TB2A, TB2B: docker/e2e/seeds/b2.py). Two phases,
chosen by BF_E2E_ONLY; between them, players buy through the service's API (Go test
TestE2EBuy, server stopped; docs/web/shop.md § 11):

  before: 1. login with the initial account, forced change;
         2. category created then activated;
         3. offer: form, "Validate as a dry run" (preview in English and in French),
            draft, activation, duplication; the modified copy (version), activated then
            paused;
         4. statistics without a purchase; prices of the native expansions checked then written;
         5. key pages on tablet and mobile (no horizontal scrolling); axe-core.
  after: 1. login (password already changed);
         2. statistics, page of the offer, purchase log, filter, CSV export;
         3. refund of a purchase (reason, confirmation, sensitive mode); the "Shop" tab
            of the player's record and the audit log show it.

Variables: BF_E2E_HOST, BF_E2E_ADMIN_PASSWORD, BF_E2E_NEW_PASSWORD, BF_E2E_PREFIX (b2-),
BF_E2E_OUT (/out), BF_E2E_ONLY (before, after). Exit code 0 if everything passes.
"""
import json
import os
import socket
import sys
import threading

from playwright.sync_api import sync_playwright

HOST = os.environ.get("BF_E2E_HOST", "bfserver")
ADMIN = "http://127.0.0.1:9091"
INITIAL = os.environ.get("BF_E2E_ADMIN_PASSWORD", "")
NEW_PASSWORD = os.environ.get("BF_E2E_NEW_PASSWORD", "Browser test of the B2 shop")
PREFIX = os.environ.get("BF_E2E_PREFIX", "b2-")
OUT = os.environ.get("BF_E2E_OUT", "/out")
ONLY = os.environ.get("BF_E2E_ONLY", "before")
AXE = "/vendor/axe.min.js"

failures = []
report = {"phase": ONLY, "pages": [], "axe": {}, "failures": failures, "notes": []}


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
    path = os.path.join(OUT, f"{PREFIX}{ONLY}-{name}.png")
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


def confirmed(page, selector):
    """Clicks a button with a confirmation, confirms in the dialog, waits for the next page."""
    page.click(selector)
    page.wait_for_selector("dialog[open] #confirm-ok", timeout=5000)
    with page.expect_navigation():
        page.click("dialog[open] #confirm-ok")


def text(page):
    """The text of the page (not its HTML: apostrophes unescaped; not its rendering: no CSS
    text-transform)."""
    return page.text_content("body")


def fill_offer(page, title_en, title_fr):
    # What it gives and costs: a button adds each row, without writing anything.
    submit(page, "button[name=op][value='add:gems']")
    page.fill("#lot0_n", "5")
    submit(page, "button[name=op][value='addcost:zel']")
    page.fill("#cost0_n", "1000")
    page.select_option("#category", "1")
    # The offer is bilingual on purpose: its French texts are content the players read.
    page.fill("#title_en", title_en)
    page.fill("#title_fr", title_fr)
    page.fill("#text_en", "Five gems for a thousand zel.")
    page.fill("#text_fr", "Cinq gemmes pour mille zel.")
    page.fill("#player_limit", "2")
    page.select_option("#limit_reset", "never")
    page.check("#always")


def before(page, context):
    # 1. Login, forced change.
    page.goto(ADMIN + "/login")
    page.fill("#login", "admin")
    page.fill("#password", INITIAL)
    page.click("button[type=submit]")
    page.wait_for_url("**/password")
    page.fill("#new", NEW_PASSWORD)
    page.fill("#confirm", NEW_PASSWORD)
    page.click("form[action='/password'] button[type=submit]")
    page.wait_for_url("**/?ok=password")
    check(page.locator("nav a[href='/shop']").count() >= 1, "menu: entry \"Shop\"")

    page.goto(ADMIN + "/shop")
    check("No offers" in text(page), "empty list")
    shot(page, "offers-empty-1280")
    axe(page, "offers-empty")

    # 2. Category.
    page.goto(ADMIN + "/shop/categories")
    page.fill("#title_en", "E2E Bundles")
    page.fill("#title_fr", "Lots E2E")
    page.fill("#image", "bundle_e2e.png")
    page.fill("#sort_order", "1")
    submit(page, "form[action='/shop/categories'] button[type=submit]")
    check("/shop/categories/1?done=category" in page.url and "Draft" in text(page), "section created as a draft")
    submit(page, "form[action='/shop/categories/1/activate'] button[type=submit]")
    check("done=cat-state" in page.url and "Live" in text(page), "section shown")
    shot(page, "category-1280")
    axe(page, "category")

    # 3. Offer: dry run, draft, activation, duplication.
    page.goto(ADMIN + "/shop/new")
    shot(page, "new-1280")
    axe(page, "new")
    fill_offer(page, "E2E gem pack", "Pack de gemmes E2E")
    page.wait_for_function("document.querySelector('#sh-read').textContent.includes('5 gems')")
    content = text(page)
    check("the player receives" in content and "2 times per player" in content, "offer read back while typing")
    check(page.locator(".sh-phone").count() == 2, "preview in English and in French")
    shot(page, "preview-1280")
    axe(page, "preview")
    submit(page, ".savebar button[name=op][value=save]")
    check("/shop/offers/1?done=draft" in page.url, f"draft saved ({page.url})")
    submit(page, "form[action='/shop/offers/1/activate'] button[type=submit]")
    check("done=active" in page.url and "The offer is on sale" in text(page) and "And now?" in text(page), "offer activated, on sale")
    shot(page, "offer-active-1280")
    axe(page, "offer")
    page.click("a[href='/shop/new?from=1']")
    page.wait_for_url("**/shop/new?from=1")
    check(page.input_value("#title_en") == "E2E gem pack", "copy: the form is filled in")
    submit(page, ".savebar button[name=op][value=save]")
    check("/shop/offers/2?done=draft" in page.url and "draft" in text(page).lower(), "copy as a draft")
    # The modified copy (version 1 → 2), activated then paused.
    page.goto(ADMIN + "/shop/offers/2/edit")
    check(page.input_value("input[name=version]") == "1", "form: version 1")
    page.fill("#title_en", "E2E gem pack (copy)")
    submit(page, ".savebar button[name=op][value=save]")
    check("done=modified" in page.url and "version 2" in text(page), "modified copy: version 2")
    submit(page, "form[action='/shop/offers/2/activate'] button[type=submit]")
    submit(page, "main .sh-acts form[action='/shop/offers/2/suspend'] button[type=submit]")
    check("done=suspended" in page.url and "paused" in text(page), "copy paused")
    page.goto(ADMIN + "/shop")
    content = text(page)
    check("E2E gem pack" in content and "E2E gem pack (copy)" in content and "Always on sale" in content and "paused" in content,
          "list: the offer on sale and the paused copy")
    shot(page, "offers-1280")
    axe(page, "offers")
    page.goto(ADMIN + "/shop?filter=suspended")
    check("E2E gem pack (copy)" in page.content() and "/shop/offers/1\"" not in page.content(), "filter \"paused\"")

    # 4. Statistics without a purchase; prices of the native expansions.
    page.goto(ADMIN + "/shop/statistics")
    check("No purchases over the range" in text(page), "empty statistics")
    shot(page, "stats-empty-1280")
    axe(page, "stats-empty")
    page.goto(ADMIN + "/shop/expansions")
    check("original prices" in text(page) and page.input_value("#I73XkAQi") != "", "native prices read from define_mst")
    page.fill("#I73XkAQi", "2")
    submit(page, ".savebar-actions button[name=op][value=check]")
    content = text(page)
    check("Dry-run check" in content and ("next startup" in content or "next server startup" in content), "prices: dry-run check")
    submit(page, ".savebar-actions button[name=op][value=write]")
    check("done=saved" in page.url and "changed prices" in text(page) and page.input_value("#I73XkAQi") == "2",
          "prices: written to the overlay")
    shot(page, "zooms-1280")
    axe(page, "zooms")

    # 5. Tablet and mobile.
    state = context.storage_state()
    return state


def after(page):
    page.goto(ADMIN + "/login")
    page.fill("#login", "admin")
    page.fill("#password", NEW_PASSWORD)
    page.click("button[type=submit]")
    page.wait_for_url(ADMIN + "/**")

    page.goto(ADMIN + "/shop/statistics")
    content = text(page)
    check("E2E gem pack" in content and "No purchases over the range" not in content, "statistics: the purchases of the day")
    shot(page, "stats-1280")
    axe(page, "stats")
    page.goto(ADMIN + "/shop/offers/1")
    content = text(page)
    check("Distinct buyers" in content and "All the purchases of this offer" in content and "TB2A" in content, "offer page: statistics and last purchases")
    shot(page, "offer-sales-1280")
    page.goto(ADMIN + "/shop/purchases")
    check("2 purchases" in text(page), "purchase log: 2")
    shot(page, "purchases-1280")
    axe(page, "purchases")
    page.goto(ADMIN + "/shop/purchases?player=TB2A")
    check("1 purchase" in text(page), "filter by player")
    export = page.locator("a[href^='/shop/purchases/export']").get_attribute("href")
    res = page.request.get(ADMIN + export)
    body = res.text()
    check(res.status == 200 and res.headers.get("content-type", "").startswith("text/csv"), f"CSV export: {res.status}")
    lines = [line for line in body.splitlines() if line]
    check(len(lines) == 2 and lines[0].startswith("purchase,date,player") and ",TB2A," in lines[1], f"CSV export: {lines[:3]}")
    with open(os.path.join(OUT, f"{PREFIX}achats.csv"), "w") as f:
        f.write(body)

    # Refund of TB2A's purchase.
    page.click(".sh-log a[href^='/shop/purchases/']")
    page.wait_for_load_state()
    purchase = page.url.split("?")[0]
    check("1 pending" in text(page), "purchase: the gift waits in the box")
    shot(page, "purchase-1280")
    axe(page, "purchase")
    page.fill("#reason", "B2 test: refund")
    submit(page, "form[action$='/refund'] button[type=submit]")
    if "/reauth" in page.url:
        note("sensitive mode: password asked again")
        page.fill("input[type=password]", NEW_PASSWORD)
        submit(page, "form[action='/reauth'] button[type=submit]")
        check("/reauth/resume" in page.url and "B2 test: refund" in text(page), f"refund: the form was not kept ({page.url})")
        submit(page, "button[name=op][value=send]")
    else:
        note("sensitive mode: recent login, no re-entry")
    content = text(page)
    check("done=refunded" in page.url and "Gifts of the refund" in content and "refunded" in content, f"purchase refunded ({page.url})")
    shot(page, "purchase-refunded-1280")
    page.goto(ADMIN + "/players/TB2A/shop")
    check("refunded" in text(page), "player's record: Shop tab, purchase refunded")
    shot(page, "player-shop-1280")
    axe(page, "player-shop")
    page.goto(ADMIN + "/audit-log?action=shop.purchase.refund")
    check("shop.purchase.refund" in page.content(), "audit log: the refund")
    shot(page, "journal-1280")


def main():
    os.makedirs(OUT, exist_ok=True)
    relay(9091, HOST, 9091)
    with sync_playwright() as pw:
        browser = pw.chromium.launch()

        def context(width, height, mobile=False, state=None):
            return browser.new_context(viewport={"width": width, "height": height}, device_scale_factor=2 if mobile else 1,
                                       is_mobile=mobile, has_touch=mobile, bypass_csp=True, locale="fr-FR",
                                       timezone_id="Europe/Paris", storage_state=state)

        ctx = context(1280, 900)
        page = ctx.new_page()
        if ONLY == "after":
            after(page)
        else:
            state = before(page, ctx)
            for label, (w, h, mobile) in {"768": (768, 1024, False), "375": (375, 812, True)}.items():
                small = context(w, h, mobile, state)
                p = small.new_page()
                for path, name in [("/shop", "offers"), ("/shop/new", "new"), ("/shop/offers/1", "offer"),
                                   ("/shop/categories", "categories"), ("/shop/purchases", "purchases"),
                                   ("/shop/statistics", "stats"), ("/shop/expansions", "zooms")]:
                    p.goto(ADMIN + path)
                    no_horizontal_scroll(p, f"{name} {label}")
                    shot(p, f"{name}-{label}")
                if mobile:
                    axe(p, "zooms-375")
                small.close()
        browser.close()

    with open(os.path.join(OUT, f"{PREFIX}{ONLY}-report.json"), "w") as f:
        json.dump(report, f, ensure_ascii=False, indent=1)
    print(f"{len(failures)} failure(s)", flush=True)
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
