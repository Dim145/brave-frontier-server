"""Browser test of batch W11 (in-game pages), Playwright in a container.

Started by scripts/web-e2e.sh (BF_E2E_SCRIPT=docker/e2e/w11.py) in the pinned Playwright
image, on the Docker network of a stack whose in-game pages are on (BF_WEB_GAME_PAGES). The
admin is not used: BF_E2E_ADMIN_PASSWORD can be anything.

Flow, in the window of the game's WebView (320 x 464):
  1. each page, with the parameters the client adds to it: expected content, Close button
     (bfcall://closewebview) except on the browser's page and on the terms (client window
     with native buttons), headers (CSP without script, no cookie), no console error;
  2. tabs of Frontier Hunter and list of the gates followed by clicking (pages without
     script);
  3. no horizontal scrolling at 320 nor at 300 px, 44 px targets, axe-core;
  4. the terms in the small box of the first launch (320 x 280).

Variables: BF_E2E_HOST, BF_E2E_PREFIX (w11-), BF_E2E_OUT (/out). Exit code 0 if everything
passes.
"""
import json
import os
import sys

from playwright.sync_api import sync_playwright

HOST = os.environ.get("BF_E2E_HOST", "bfserver")
GAME = f"http://{HOST}:8080"
PREFIX = os.environ.get("BF_E2E_PREFIX", "w11-")
OUT = os.environ.get("BF_E2E_OUT", "/out")
AXE = "/vendor/axe.min.js"
FRIEND = "271828182"

failures = []
report = {"pages": [], "axe": {}, "failures": failures, "notes": []}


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
        note("axe-core absent")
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


def targets(page, label):
    """The touch targets (Close, tabs, list links, folds) are 44 px high."""
    small = page.evaluate("""() => [...document.querySelectorAll('.game-close a, .game-tabs a, .gate-list a, .gate-group summary, .contact-action a, .game-foot a')]
        .map(e => ({text: e.textContent.trim().slice(0, 30), h: Math.round(e.getBoundingClientRect().height)}))
        .filter(e => e.h < 44)""")
    check(not small, f"{label}: targets under 44 px: {small}")


def visit(ctx, name, path, wants, close=True, absent=()):
    """Opens a page at 320 x 464, checks it, takes its screenshots; returns the open page."""
    page = ctx.new_page()
    errors = []
    page.on("console", lambda m: errors.append(m.text) if m.type == "error" else None)
    page.on("pageerror", lambda e: errors.append(str(e)))
    response = page.goto(GAME + path)
    headers = response.headers
    check(response.status == 200, f"{name}: status {response.status}")
    csp = headers.get("content-security-policy", "")
    check("default-src 'none'" in csp and "script-src" not in csp and "unsafe" not in csp, f"{name}: CSP {csp!r}")
    check("set-cookie" not in headers and "server" not in headers and "strict-transport-security" not in headers,
          f"{name}: headers {sorted(headers)}")
    text = page.inner_text("body")
    for want in wants:
        check(want in text, f"{name}: text missing {want!r}")
    for bad in absent:
        check(bad not in text, f"{name}: text present {bad!r}")
    links = page.locator("a[href='bfcall://closewebview']").count()
    check(links == (1 if close else 0), f"{name}: {links} Close button(s)")
    check(page.locator("script").count() == 0, f"{name}: script in the page")
    background = page.evaluate("getComputedStyle(document.body).backgroundImage + getComputedStyle(document.documentElement).backgroundColor")
    check("rgba(0, 0, 0, 0)" not in background or "gradient" in background or "url(" in background, f"{name}: background not set ({background[:60]})")
    no_horizontal_scroll(page, f"{name} 320")
    targets(page, name)
    shot(page, f"{name}-320", full=False)
    shot(page, f"{name}-320-full")
    axe(page, name)
    page.set_viewport_size({"width": 300, "height": 464})
    no_horizontal_scroll(page, f"{name} 300")
    page.set_viewport_size({"width": 320, "height": 464})
    check(not errors, f"{name}: console {errors}")
    return page


def main():
    os.makedirs(OUT, exist_ok=True)
    with sync_playwright() as pw:
        browser = pw.chromium.launch()
        ctx = browser.new_context(viewport={"width": 320, "height": 464}, device_scale_factor=2, is_mobile=True, has_touch=True,
                                  bypass_csp=True, locale="en-US")
        ident = f"friendId={FRIEND}&os=2"

        visit(ctx, "news", f"//bf/web/notice/indexCtrl.php?{ident}", []).close()
        visit(ctx, "credits", f"//bf/web/info/html/credit.html?{ident}", ["Your Friend ID", FRIEND, "Licenses"]).close()
        visit(ctx, "conditions", "/bf/web/terms.htm", ["Brave Frontier Offline Mod", "AGPL"], close=False).close()
        visit(ctx, "contact", f"/bf/web/contact?contact_id=&model=Pixel%207&handle_name=Ada%20%3Cb%3E&player_id={FRIEND}&{ident}",
              ["Your details", FRIEND, "Ada <b>", "Pixel 7"]).close()
        visit(ctx, "contact-no-parameter", "/bf/web/contact", [], absent=["Your details"]).close()
        visit(ctx, "referral", f"//bf/web/friend.php?friend_id={FRIEND}", ["Your Friend ID", FRIEND], close=False).close()

        # Frontier Hunter: the three tabs, followed by clicking.
        hunter = visit(ctx, "hunter-ranking", f"//bf/web/frontier_hunter/html/index.php?friendId={FRIEND}&frohunId=97&frohunInfo=1&os=2",
                       ["Weekly ranking", "Survey week", "Hunter Rank +", "MVP awards", f"Friend ID {FRIEND}"])
        check(hunter.locator(".reward-table thead th").first.text_content() == "Place", "Frontier Hunter: Place column")
        hunter.click(".game-tabs a:has-text('Points')")
        hunter.wait_for_load_state()
        check("frohunInfo=2" in hunter.url and "Paid once a week" in hunter.inner_text("body"), "Frontier Hunter: Points tab")
        no_horizontal_scroll(hunter, "hunter-points 320")
        shot(hunter, "hunter-points-320", full=False)
        shot(hunter, "hunter-points-320-full")
        axe(hunter, "hunter-points")
        hunter.click(".game-tabs a:has-text('Hunter Rank')")
        hunter.wait_for_load_state()
        rows = hunter.locator(".reward-table tbody tr").count()
        check("frohunInfo=3" in hunter.url and rows > 50, f"Frontier Hunter: Hunter Rank ladder ({rows} rows)")
        no_horizontal_scroll(hunter, "hunter-rang 320")
        shot(hunter, "hunter-rank-320", full=False)
        axe(hunter, "hunter-rank")
        hunter.set_viewport_size({"width": 300, "height": 464})
        no_horizontal_scroll(hunter, "hunter-rang 300")
        hunter.close()
        visit(ctx, "hunter-second-button", f"//bf/web/frontier_hunter/html/index.php?friendId={FRIEND}&frohunId=97&frohunInfo=2&os=2",
              ["Paid once a week", "Zel"]).close()

        visit(ctx, "slots", f"/bf/web/slots/html/index.php?{ident}", ["Brave Medals", "Jackpot", "Chance", f"Friend ID {FRIEND}"]).close()

        # Gate: without a readable gachaInfo, the list; a gate by clicking.
        gate = visit(ctx, "gate-list", f"/bf/web/gacha/html/index.php?{ident}", ["Choose a gate", "units"])
        first = gate.locator(".gate-list a").first
        title = first.locator("span").first.inner_text()
        first.click()
        gate.wait_for_load_state()
        text = gate.inner_text("body")
        check("gate=" in gate.url and "Rates by rarity" in text and "%" in text, f"gate {title!r}: rates")
        note(f"gate opened: {title} ({gate.url.split('?')[1]})")
        no_horizontal_scroll(gate, "gate 320")
        targets(gate, "gate")
        shot(gate, "gate-320", full=False)
        shot(gate, "gate-320-full")
        axe(gate, "gate")
        gate.set_viewport_size({"width": 300, "height": 464})
        no_horizontal_scroll(gate, "gate 300")
        gate.close()

        # The terms in the acceptance box of the first launch (about 320 x 280).
        box = ctx.new_page()
        box.set_viewport_size({"width": 320, "height": 280})
        box.goto(GAME + "/bf/web/terms.htm")
        no_horizontal_scroll(box, "terms 320 x 280")
        shot(box, "conditions-box-320x280", full=False)
        box.close()

        # Switch: the paths outside the list keep the answer of the C++.
        other = ctx.new_page()
        response = other.goto(GAME + "//bf/web/other.php")
        check(response.status == 404 and "drogon" in other.inner_text("body"), "unknown path: 404 of the C++")
        other.close()
        browser.close()

    with open(os.path.join(OUT, f"{PREFIX}report.json"), "w") as f:
        json.dump(report, f, ensure_ascii=False, indent=1)
    print(f"{len(failures)} failure(s)", flush=True)
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
