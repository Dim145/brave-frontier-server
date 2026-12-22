"""Browser test of batch B3 (shop, player's page), Playwright in a container.

Run by scripts/web-e2e.sh (BF_E2E_SCRIPT=docker/e2e/b3.py) in the pinned Playwright
image, on the Docker network of a fresh stack ("admin" account never logged in) where the test
player TB3A exists, with its page token (docker/e2e/seeds/b3.py; docs/web/shop.md § 6):

  1. admin (batch B2): login, forced change; three offers entered and put on
     sale: a free gift (1,000 zel, limit 1), Vargas for 50 gems, 500 karma for
     a Vargas;
  2. player, in a window the size of the WebView (320 × 464): the Account page, its link
     "Boutique", the offers in French (the player's language); the free purchase, the purchase
     in gems, the purchase paid with a chosen unit (first without ticking it: rejection by the
     service); the limit reached; the replay of a confirmation already served; no horizontal
     scrolling; axe-core;
  3. admin: the purchase log (3), a purchase and its pending gifts, the "Shop" tab of the
     player's record.

Variables: BF_E2E_HOST, BF_E2E_ADMIN_PASSWORD, BF_E2E_NEW_PASSWORD, BF_E2E_PREFIX (b3-),
BF_E2E_OUT (/out). Exit code 0 if everything passes.
"""
import hashlib
import json
import os
import socket
import sys
import threading

from playwright.sync_api import sync_playwright

HOST = os.environ.get("BF_E2E_HOST", "bfserver")
ADMIN = "http://127.0.0.1:9091"
GAME = f"http://{HOST}:8080"
INITIAL = os.environ.get("BF_E2E_ADMIN_PASSWORD", "")
NEW_PASSWORD = os.environ.get("BF_E2E_NEW_PASSWORD", "Browser test of the B3 shop")
PREFIX = os.environ.get("BF_E2E_PREFIX", "b3-")
OUT = os.environ.get("BF_E2E_OUT", "/out")
AXE = "/vendor/axe.min.js"
# The page token set by docker/e2e/seeds/b3.py (throwaway database of the test stack).
TOKEN = hashlib.sha256(b"bf-b3 e2e page token").hexdigest()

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
    # Never the token in the report: only the path.
    report["pages"].append({"capture": os.path.basename(path), "path": page.url.split("?")[0]})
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


def new_offer(page, n, title_en, title_fr, fields, limit=""):
    # Bilingual offers on purpose: the player reads their French texts.
    page.goto(ADMIN + "/shop/new")
    page.fill("#title_en", title_en)
    page.fill("#title_fr", title_fr)
    page.fill("#text_en", "End-to-end test offer.")
    page.fill("#text_fr", "Offre de l'essai de bout en bout.")
    page.select_option("#category", "0")
    # Each row is added by its button, which sends the form; then its fields are filled in.
    for button, values in fields:
        submit(page, f"button[name=op][value='{button}']")
        for selector, value in values.items():
            page.fill(selector, value)
    if limit:
        page.fill("#player_limit", limit)
    page.check("#always")
    submit(page, ".savebar button[name=op][value=save]")
    ok = check(f"/shop/offers/{n}?done=draft" in page.url, f"offer {n} saved ({page.url})")
    if not ok:
        shot(page, f"offer-{n}-rejected")
        return
    submit(page, f"form[action='/shop/offers/{n}/activate'] button[type=submit]")
    check("done=active" in page.url and "The offer is on sale" in page.text_content("body"), f"offer {n} on sale")


def admin_setup(page):
    page.goto(ADMIN + "/login")
    page.fill("#login", "admin")
    page.fill("#password", INITIAL)
    page.click("button[type=submit]")
    page.wait_for_url("**/password")
    page.fill("#new", NEW_PASSWORD)
    page.fill("#confirm", NEW_PASSWORD)
    page.click("form[action='/password'] button[type=submit]")
    page.wait_for_url("**/?ok=password")
    new_offer(page, 1, "E2E free gift", "Cadeau gratuit E2E", [("add:zel", {"#lot0_n": "1000"})], limit="1")
    new_offer(page, 2, "E2E Vargas for gems", "Vargas contre des gemmes E2E",
              [("add:unit", {"#lot0_id": "10011", "#lot0_n": "1"}), ("addcost:gems", {"#cost0_n": "50"})])
    new_offer(page, 3, "E2E unit trade", "Échange d'unité E2E", [("add:karma", {"#lot0_n": "500"}), ("addcost:unit", {"#cost0_id": "10011", "#cost0_n": "1"})])
    page.goto(ADMIN + "/shop")
    shot(page, "admin-offers")


def card(page, title):
    """The card of an offer on the shop page."""
    return page.locator("div.offer", has=page.locator("h3", has_text=title))


def buy_from_card(page, title, label):
    with page.expect_navigation():
        card(page, title).locator("button[type=submit]").click()
    check("Confirmez votre achat" in page.content() and title in page.content(), f"{label}: confirmation page")
    no_horizontal_scroll(page, f"confirmation {label}")


def player(page):
    # The player's pages are in the player's language (TB3A: French): the French texts are the tested content.
    # The Account page and its link.
    page.goto(f"{GAME}/bf/web/account?t={TOKEN}")
    check(page.locator("a.shop").count() == 1 and page.locator("a.shop").inner_text().strip() == "Boutique",
          "Account page: link \"Boutique\"")
    shot(page, "account")
    with page.expect_navigation():
        page.click("a.shop")
    check(page.url.startswith(f"{GAME}/bf/web/shop?t="), "link of the Account page: the shop, with the token")
    content = page.content()
    for want in ["Boutique", "Cadeau gratuit E2E", "Vargas contre des gemmes E2E", "Échange d'unité E2E", "Gratuit",
                 "Prix : 50 Gemmes", "Encore 1 pour vous", "Fermer"]:
        check(want in content, f"offers: \"{want}\"")
    check("Gemmes <b>500</b>" in content, "offers: the gem balance")
    img = card(page, "Vargas contre des gemmes E2E").locator("img")
    check(img.count() == 1 and page.evaluate("i => i.complete && i.naturalWidth > 0", img.element_handle()),
          "offers: the Vargas thumbnail")
    no_horizontal_scroll(page, "offers")
    shot(page, "offers")
    axe(page, "offers")

    # 1. The free gift.
    buy_from_card(page, "Cadeau gratuit E2E", "free")
    check("Vous recevez" in page.content() and "1 000 Zel" in page.content().replace(" ", " "), "free: what is received")
    replay = page.input_value("input[name=k]")
    shot(page, "confirmation-free")
    axe(page, "confirmation")
    submit(page, "form[action='buy'] button[type=submit]")
    content = page.content()
    check("/bf/web/shop?" in page.url and "Achat effectué : Cadeau gratuit E2E." in content and "Coffre" in content,
          "free: result, in the Presents box")
    check("Limite d'achat atteinte." in card(page, "Cadeau gratuit E2E").inner_text(), "free: limit reached afterwards")
    shot(page, "result-free")

    # 2. Vargas for 50 gems.
    buy_from_card(page, "Vargas contre des gemmes E2E", "gems")
    check("50 Gemmes" in page.content() and "Vargas" in page.content(), "gems: cost and content")
    submit(page, "form[action='buy'] button[type=submit]")
    content = page.content()
    check("Achat effectué : Vargas contre des gemmes E2E." in content and "Gemmes <b>450</b>" in content
          and "se mettent à jour" in content, "gems: result and balance")
    shot(page, "result-gems")

    # 3. 500 karma for a chosen Vargas: first without ticking anything (rejection by the service).
    buy_from_card(page, "Échange d'unité E2E", "unit")
    boxes = page.locator("input[type=checkbox][name=u]")
    check(boxes.count() == 2, f"unit: {boxes.count()} units offered (2 expected)")
    shot(page, "confirmation-unit")
    submit(page, "form[action='buy'] button[type=submit]")
    check("Choisissez exactement 1 unité(s) à donner." in page.content(), "unit: rejection without a unit ticked")
    boxes = page.locator("input[type=checkbox][name=u]")
    boxes.first.check()
    shot(page, "confirmation-unit-checked")
    submit(page, "form[action='buy'] button[type=submit]")
    content = page.content()
    check("Achat effectué : Échange d'unité E2E." in content and "restent affichées" in content, "unit: result")
    shot(page, "result-unit")
    no_horizontal_scroll(page, "result")

    # 4. Replay: the form of the first purchase sent again as it is does not make a second purchase.
    res = page.request.post(f"{GAME}/bf/web/shop/buy", form={"t": TOKEN, "o": "1", "v": "1", "q": "1", "k": replay},
                            max_redirects=0)
    location = res.headers.get("location", "")
    check(res.status == 303 and "r=1" in location, f"replay: {res.status} {location.split('t=')[0]}")
    if location.startswith("../shop?"):
        page.goto(f"{GAME}/bf/web/{location[3:]}")
    check("rien n'a été débité une seconde fois" in page.content(), "replay: the message")


def csp_enforced(browser):
    """Without bypassing the CSP (the other windows do, for axe-core): the page's stylesheet
    applies (allowed by its digest) and the thumbnail loads (img-src 'self')."""
    ctx = browser.new_context(viewport={"width": 320, "height": 464}, locale="fr-FR")
    page = ctx.new_page()
    blocked = []
    page.on("console", lambda m: blocked.append(m.text) if "Content Security Policy" in m.text else None)
    page.goto(f"{GAME}/bf/web/shop?t={TOKEN}")
    bg = page.evaluate("getComputedStyle(document.body).backgroundColor")
    check(bg == "rgb(7, 10, 20)", f"CSP applied: background {bg}")
    img = card(page, "Vargas contre des gemmes E2E").locator("img")
    check(img.count() == 1 and page.evaluate("i => i.complete && i.naturalWidth > 0", img.element_handle()),
          "CSP applied: the thumbnail loads")
    check(not blocked, f"CSP applied: nothing blocked ({blocked[:2]})")
    ctx.close()


def admin_check(page):
    page.goto(ADMIN + "/shop/purchases")
    check("3 purchases" in page.text_content("body"), "purchase log: 3")
    shot(page, "admin-purchases")
    page.goto(ADMIN + "/shop/purchases/1")
    content = page.text_content("body")
    check("TB3A" in content and "pending" in content, "purchase 1: the gift waits in the box")
    shot(page, "admin-purchase-1")
    page.goto(ADMIN + "/players/TB3A/shop")
    content = page.content()
    check("Cadeau gratuit E2E" in content or "E2E free gift" in content, "player's record: Shop tab")
    shot(page, "admin-player-shop")


def main():
    os.makedirs(OUT, exist_ok=True)
    relay(9091, HOST, 9091)
    with sync_playwright() as pw:
        browser = pw.chromium.launch()
        admin_ctx = browser.new_context(viewport={"width": 1280, "height": 900}, locale="fr-FR", timezone_id="Europe/Paris",
                                        bypass_csp=True)
        admin = admin_ctx.new_page()
        admin_setup(admin)
        # The game's WebView: 320 × 464, touch (CSP bypassed to inject axe-core).
        game_ctx = browser.new_context(viewport={"width": 320, "height": 464}, device_scale_factor=2, is_mobile=True,
                                       has_touch=True, locale="fr-FR", timezone_id="Europe/Paris", bypass_csp=True)
        player(game_ctx.new_page())
        csp_enforced(browser)
        admin_check(admin)
        browser.close()
    with open(os.path.join(OUT, f"{PREFIX}report.json"), "w") as f:
        json.dump(report, f, ensure_ascii=False, indent=1)
    print(f"{len(failures)} failure(s)", flush=True)
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
