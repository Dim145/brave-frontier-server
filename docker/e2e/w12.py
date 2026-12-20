"""Browser test of batch W12 (public site), Playwright in a container.

Run by scripts/web-e2e.sh (BF_E2E_SCRIPT=docker/e2e/w12.py) in the pinned Playwright image,
on the Docker network of a stack whose public site is on (BF_WEB_PUBLIC). The admin is not
used: BF_E2E_ADMIN_PASSWORD can be anything.

Flow:
  1. each page in English at 375, 768 and 1280 px: status, headers (strict CSP, noindex,
     cache, ETag, no cookie), no console error, no outside resource, no horizontal
     scrolling, a single main heading, images loaded or CSS fallback;
  2. the navigation: tab bar fixed at the bottom on a phone (five tabs, 44 px targets),
     inline in the header on a wide screen ("Calendar" as well);
  3. the key pages in French (?lang=fr), the language kept from link to link;
  4. a walk without JavaScript: home, week, gate, unit, search, filters, pagination,
     language switch;
  5. with JavaScript: the local time added next to UTC, countdowns;
  6. axe-core (WCAG 2.2 AA) on each page, phone and wide screen;
  7. 304 on If-None-Match, and the serving time of a kept page;
  8. the battle sprite of a unit sheet (docs/web/public-site.md): laid on the illustration at
     its real size, "Battle" at an integer scale without smoothing, the sequences, the
     keyboard, the 44 px targets, without JavaScript, with reduced motion (still image), a
     sheet without animation, axe-core in each state; screenshots "battle-…". Replayed under
     each engine of BF_E2E_BROWSERS (screenshots "…-firefox", "…-webkit");
  9. the daily tasks on /week, the captures and rewards of a sheet, the "Capture" and
     "Reward" filters of the list; screenshots "get-…";
 10. at 768 px, the lone card of a two-column grid fills its row; the canonical link
     (absolute with BF_E2E_BASE_URL, absent otherwise);
 11. the redesign (docs/web/public-site.md, "Look and style sheets"): each HUD plate of the
     home's battle hero plays its unit's Brave Burst (the caption of that unit shows), or the
     hero stands without a party; the route marks today (on the home page and /week, where
     the day links lead to the Vortex panels and the gold line reaches today's stop, also with
     reduced motion and without JavaScript); the versus columns link to their gates and stay
     parallel at rest and under the pointer; no row list has its first item out of line; /gates
     filtered shows its featured matches as cards; the gate, unit and compare pages' heroes;
     the calendar as one block per week on a phone; the error page's sealed door and ways
     back; no horizontal scrolling at 320 px; screenshots named after what they show;
 12. guards of the redesign's review fixes, one small check each: the versus columns under
     keyboard focus and their rate label; no line starting with "·"; French spacing; the
     "Pause animations" control and the endless animations; a long server name; text at 200 %;
     forced colours; the site's 404 and trailing-slash redirect next to the game's paths; the
     markup (aria-current, lang="en", search outcome in the title, render-blocking anchor,
     compare headers, rarity chip names); no view transition on a filter change.

Variables: BF_E2E_HOST, BF_E2E_PREFIX (w12-), BF_E2E_OUT (/out), and, passed through by
scripts/web-e2e.sh: BF_E2E_UNITS (the units of item 8; default "860978,10017,20956": two
Omni units and the widest sprite; a unit the server lacks is skipped), BF_E2E_ONLY
("battle": item 8 only; "obtain": items 9 and 10 only; "redesign": items 11 and 12 only), BF_E2E_BROWSERS (the engines of
item 8, default "chromium"; "chromium,firefox,webkit"), BF_E2E_BASE_URL (the public
address given to the stack by BF_WEB_BASE_URL, "" otherwise) and BF_E2E_KEPT_MS (the bound of
item 7 on the median serving time, default 50; to raise against a server in dev mode).
Exit code 0 if everything passes.
"""
import json
import os
import re
import statistics
import sys
import time

from playwright.sync_api import sync_playwright

HOST = os.environ.get("BF_E2E_HOST", "bfserver")
SITE = f"http://{HOST}:8080"
PREFIX = os.environ.get("BF_E2E_PREFIX", "w12-")
OUT = os.environ.get("BF_E2E_OUT", "/out")
AXE = "/vendor/axe.min.js"
MAX_SHOT = 4200  # maximum height of a full-page screenshot, in CSS pixels
UNITS = [u for u in os.environ.get("BF_E2E_UNITS", "860978,10017,20956").split(",") if u]
ONLY = os.environ.get("BF_E2E_ONLY", "")
BROWSERS = [b for b in os.environ.get("BF_E2E_BROWSERS", "chromium").split(",") if b in ("chromium", "firefox", "webkit")] or ["chromium"]
BASE_URL = os.environ.get("BF_E2E_BASE_URL", "").rstrip("/")
# Bound on the median serving time of a kept page (item 7). A server in dev mode
# (BF_WEB_DEV_DIR) keeps no page and parses its templates again on every request: its pages
# take 45 to 50 ms where a kept one takes a few, so a run against such a server raises it.
KEPT_MS = float(os.environ.get("BF_E2E_KEPT_MS", "50"))
ENGINE = "chromium"  # the current engine (item 8)
# The tiers of the sprite scale: stageTiers and stageInner (internal/webpublic/battle.go).
STAGE_TIERS = [286, 326, 340, 396, 460, 516, 620, 700]
STAGE_INNER = 0.96
MAX_ZOOM = 5

SIZES = {
    "375": {"viewport": {"width": 375, "height": 812}, "device_scale_factor": 2, "is_mobile": True, "has_touch": True},
    "768": {"viewport": {"width": 768, "height": 1024}, "device_scale_factor": 1, "has_touch": True},
    "1280": {"viewport": {"width": 1280, "height": 900}, "device_scale_factor": 1},
}

failures = []
report = {"pages": [], "axe": {}, "failures": failures, "notes": [], "measures": {}}


def check(cond, message):
    if not cond:
        if ENGINE != "chromium":
            message = f"[{ENGINE}] {message}"
        failures.append(message)
        print("FAIL:", message, flush=True)
    return cond


def engine_name(name):
    """The name of a screenshot: those of the other engines carry their engine's name."""
    return name if ENGINE == "chromium" else f"{name}-{ENGINE}"


def sizes():
    """The screen sizes for the current engine: Firefox does not emulate a phone (isMobile)."""
    if ENGINE != "firefox":
        return SIZES
    return {k: {o: v for o, v in opts.items() if o != "is_mobile"} for k, opts in SIZES.items()}


def note(message):
    report["notes"].append(message)
    print("note:", message, flush=True)


# Pages already captured (see watch: Playwright's screenshot under WebKit).
CAPTURED = set()


def shot(page, name, full=False):
    """Screenshot of the viewport, or of the whole page: the viewport then takes the height of
    the document (a fixed bar stays in place, at the bottom), up to MAX_SHOT."""
    CAPTURED.add(id(page))
    path = os.path.join(OUT, f"{PREFIX}{engine_name(name)}.png")
    if full:
        size = page.viewport_size
        height = page.evaluate("document.documentElement.scrollHeight")
        page.set_viewport_size({"width": size["width"], "height": max(size["height"], min(height, MAX_SHOT))})
        try:
            page.wait_for_load_state("networkidle", timeout=15000)
        except Exception:  # images throttled per address (429) can keep the network busy
            note(f"{name}: network still busy after 15 s, captured anyway")
        page.screenshot(path=path)
        page.set_viewport_size(size)
    else:
        page.screenshot(path=path)
    report["pages"].append({"capture": os.path.basename(path), "url": page.url})
    print("capture", os.path.basename(path), flush=True)


def no_horizontal_scroll(page, label):
    width = page.evaluate("document.documentElement.scrollWidth - document.documentElement.clientWidth")
    check(width <= 1, f"{label}: horizontal scrolling of {width} px")


# The finite time-based animations and transitions under an element (the document when null)
# end; the endless ones and those driven by scrolling, which never finish, are left running.
SETTLE_JS = """sel => Promise.race([new Promise(r => setTimeout(r, 3000)),
    Promise.all((sel ? document.querySelector(sel).getAnimations({subtree: true}) : document.getAnimations())
        .filter(a => a.timeline instanceof DocumentTimeline && a.effect && a.effect.getComputedTiming().iterations !== Infinity)
        .map(a => a.finished.catch(() => null)))])"""


def settle(page, selector=None):
    """Waits until the finite animations under selector (the whole page by default) have ended,
    3 s at most."""
    page.evaluate(SETTLE_JS, selector)


def wait_until(page, expression, arg=None, timeout=5000):
    """Waits until expression (a function of arg) is true; False if it never is. Polled from here:
    wait_for_function never returns in a page whose JavaScript is off, evaluate does."""
    end = time.monotonic() + timeout / 1000
    while not page.evaluate(expression, arg):
        if time.monotonic() > end:
            return False
        page.wait_for_timeout(100)
    return True


def run_axe(page, label):
    if not os.path.exists(AXE):
        note("axe-core missing")
        return
    # Entrance animations (the home page's hero fades in) end before the contrast is measured:
    # a text caught mid-fade is reported under 4.5:1. Same wait as docker/e2e/w14_a11y.py.
    settle(page)
    page.add_script_tag(path=AXE)
    result = page.evaluate("""async () => {
        const r = await axe.run(document, {runOnly: {type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21aa', 'wcag22aa']}});
        return r.violations.map(v => ({id: v.id, impact: v.impact, nodes: v.nodes.length,
            targets: v.nodes.slice(0, 4).map(n => n.target.join(' '))}));
    }""")
    report["axe"][label] = result
    check(not result, f"axe {label}: {json.dumps(result, ensure_ascii=False)}")


def watch(page, label):
    """Console errors (content policy rejections included) and resources requested outside
    the site."""
    errors, outside = [], []

    def console(m):
        # Chromium reports that Cross-Origin-Opener-Policy is ignored over HTTP outside the
        # loopback (the test's Docker network); and an intended 404 page is an "error".
        if m.type != "error" or "Cross-Origin-Opener-Policy" in m.text or "status of 404" in m.text:
            return
        # Under WebKit, Playwright's screenshot puts its own stylesheet in the page, which the
        # site's content policy rejects: the error comes from the test, not from the site
        # (checked: no error before the first screenshot). So it does not count once the page
        # is captured; before that, an inline style of the site would still be caught.
        if ENGINE == "webkit" and id(page) in CAPTURED and "Refused to apply a stylesheet" in m.text:
            return
        errors.append(m.text)

    page.on("console", console)
    page.on("pageerror", lambda e: errors.append(str(e)))
    page.on("request", lambda r: outside.append(r.url) if not r.url.startswith(SITE) and not r.url.startswith("data:") else None)
    return errors, outside


def small_targets(page):
    """The touch targets of the navigation and of the controls under 44 px high."""
    return page.evaluate("""() => [...document.querySelectorAll(
        '.site-nav a, .anchor-nav a, .jump-nav a, .chip-face, .btn, .more-link, .footer-nav a, .page-crumb a, .hero-status, .view-opt span, .seq-opt span')]
        .filter(e => e.getClientRects().length && getComputedStyle(e).visibility !== 'hidden')
        .map(e => ({text: e.textContent.trim().slice(0, 30), h: Math.round(e.getBoundingClientRect().height)}))
        .filter(e => e.h < 44)""")


def coarse_pointer(page):
    """Does the engine emulate a touch pointer? (the 44 px targets depend on it; Firefox does not emulate it)"""
    return page.evaluate("matchMedia('(pointer: coarse)').matches")


def broken_images(page):
    return page.evaluate("""() => [...document.images].filter(i => i.complete && i.naturalWidth === 0).map(i => i.getAttribute('src'))""")


def visit(ctx, size, name, path, wants=(), status=200, full=False, lang="en"):
    """Opens a page, checks it and captures it; returns the open page."""
    label = f"{name} {size}" + ("" if lang == "en" else f" ({lang})")
    page = ctx.new_page()
    errors, outside = watch(page, label)
    response = page.goto(SITE + path, wait_until="networkidle")
    headers = response.headers
    check(response.status == status, f"{label}: status {response.status}")
    csp = headers.get("content-security-policy", "")
    check("default-src 'none'" in csp and "script-src 'self'" in csp and "unsafe" not in csp, f"{label}: CSP {csp!r}")
    check(headers.get("x-robots-tag") == "noindex", f"{label}: X-Robots-Tag {headers.get('x-robots-tag')!r}")
    check("set-cookie" not in headers, f"{label}: cookie set")
    if status == 200:
        check(headers.get("cache-control") == "public, max-age=60" and headers.get("etag", "").startswith('W/"'),
              f"{label}: cache {headers.get('cache-control')!r}, ETag {headers.get('etag')!r}")
    check(page.get_attribute("html", "lang") == lang, f"{label}: language {page.get_attribute('html', 'lang')!r}")
    check(page.locator("h1").count() == 1, f"{label}: {page.locator('h1').count()} main headings")
    check(page.locator("link[rel=alternate][hreflang]").count() == 3, f"{label}: language variants (hreflang)")
    text = page.inner_text("body").lower()  # some labels are put in capitals by the stylesheet
    for want in wants:
        check(want.lower() in text, f"{label}: missing text {want!r}")
    no_horizontal_scroll(page, label)
    if size == "375" and coarse_pointer(page):
        small = small_targets(page)
        check(not small, f"{label}: targets under 44 px: {small}")
    shot(page, f"{name}-{size}" + ("" if lang == "en" else f"-{lang}"), full=full)
    bad = broken_images(page)
    check(not bad, f"{label}: broken images {bad[:5]}")
    check(not errors, f"{label}: console {errors[:3]}")
    check(not outside, f"{label}: outside resources {outside[:3]}")
    return page


def navigation(page, size):
    """The navigation: tab bar at the bottom on a phone, inline in the header from 900 px."""
    info = page.evaluate("""() => {
        const nav = document.querySelector('.site-nav');
        const links = [...nav.querySelectorAll('a')].filter(a => a.getClientRects().length);
        const r = nav.getBoundingClientRect();
        return {position: getComputedStyle(nav).position, bottom: Math.round(r.bottom), top: Math.round(r.top),
                height: window.innerHeight, labels: links.map(a => a.textContent.trim()),
                heights: links.map(a => Math.round(a.getBoundingClientRect().height))};
    }""")
    if size == "1280":
        check(info["position"] != "fixed" and info["top"] < 80, f"navigation {size}: {info}")
        # The bounties page, when the admin turned it on, is a seventh entry.
        check(info["labels"][:6] == ["Home", "This week", "Calendar", "Gates", "Units", "News"] and info["labels"][6:] in ([], ["Bounty hunting"]),
              f"navigation {size}: {info['labels']}")
    else:
        check(info["position"] == "fixed" and abs(info["bottom"] - info["height"]) <= 1, f"tab bar {size}: {info}")
        check(info["labels"] == ["Home", "This week", "Gates", "Units", "News"], f"tab bar {size}: {info['labels']}")
        check(all(h >= 44 for h in info["heights"]), f"tab bar {size}: heights {info['heights']}")
    report["notes"].append(f"navigation {size}: {info['position']}, {info['labels']}")


def discover(ctx):
    """A featured gate, a fixed gate and a unit of the server, read on the pages."""
    page = ctx.new_page()
    page.goto(SITE + "/gates", wait_until="domcontentloaded")
    featured = page.locator("#featured .vs-link").first.get_attribute("href") if page.locator("#featured .vs-link").count() else None
    fixed = page.locator("#open .gate-title a").first.get_attribute("href") if page.locator("#open").count() else None
    gate = featured or fixed or page.locator(".gate-title a").first.get_attribute("href")
    page.goto(SITE + gate, wait_until="domcontentloaded")
    unit = page.locator(".unit-row-name[href]").first.get_attribute("href")
    page.close()
    return gate, fixed or gate, unit


def click_nav(page, selector):
    """Follows a link or submits a form, then lets the cross-document fade end: during it,
    the old page's snapshot covers the new one and a click does not reach the page."""
    page.click(selector)
    page.wait_for_load_state()
    # The fade starts at the new page's first rendering, which can come after "load": it is
    # waited for (1 s at most: a navigation without a transition shows none), then its end.
    if wait_until(page, f"() => !({VT_DONE})()", timeout=1000):
        check(wait_until(page, VT_DONE), f"view transition still running after {selector}")


# No cross-document view transition left on the page (its animations run on ::view-transition-*).
VT_DONE = """() => !document.getAnimations().some(a => (a.effect && a.effect.pseudoElement || '').startsWith('::view-transition'))"""


def without_javascript(browser):
    """The site without JavaScript, on a phone: everything is reached through links and a form."""
    ctx = browser.new_context(java_script_enabled=False, locale="en-US", **SIZES["375"])
    page = ctx.new_page()
    page.goto(SITE + "/")
    check(re.search(r"\d+[dhm]", page.inner_text(".route-head .plate-value") or ""), "without JS: countdown rendered by the server")
    check(page.locator(".local").count() == 0, "without JS: local time added")
    click_nav(page, ".site-nav a:has-text('This week')")
    check(page.url.endswith("/week") and page.locator("h1").inner_text().strip().lower() == "this week", f"without JS: week ({page.url})")
    check("UTC" in page.inner_text("time[data-local] >> nth=0"), "without JS: the resets in UTC")
    shot(page, "nojs-week-375")
    gate_link = "#gates :is(.vs-link, .gate-title a)"
    if page.locator(gate_link).count():
        click_nav(page, gate_link + " >> nth=0")
        check("/gates/" in page.url and page.locator(".rarity-group").count() > 0, f"without JS: gate ({page.url})")
        click_nav(page, ".unit-row-name[href] >> nth=0")
        check("/units/" in page.url and page.locator(".stat-line").count() == 4, f"without JS: unit sheet ({page.url})")
        shot(page, "nojs-unit-375")
    click_nav(page, ".site-nav a:has-text('Units')")
    total = page.inner_text(".result-count")
    page.fill("#q", "vargas")
    page.press("#q", "Enter")
    check("q=vargas" in page.url and page.locator(".unit-card").count() > 0, f"without JS: search ({page.url})")
    check(all("vargas" in n.lower() for n in page.locator(".unit-card-name").all_inner_texts()), "without JS: search results")
    shot(page, "nojs-search-375")
    click_nav(page, "a:has-text('Reset')")
    page.check("input[name=element][value=fire]", force=True)
    page.check("input[name=rarity][value='7']", force=True)
    page.select_option("#sort", "atk")
    click_nav(page, "button[type=submit]")
    check("element=fire" in page.url and "rarity=7" in page.url and "sort=atk" in page.url, f"without JS: filters ({page.url})")
    check(page.inner_text(".result-count") != total, "without JS: the filtered list has the same count")
    check(page.locator("form.filters input[name=element][value=fire]").is_checked(), "without JS: filter not kept")
    shot(page, "nojs-filters-375")
    if page.locator(".pagination a[rel=next]").count():
        click_nav(page, ".pagination a[rel=next]")
        check("page=2" in page.url and "element=fire" in page.url, f"without JS: next page ({page.url})")
    click_nav(page, ".lang-switch a[lang=fr]")
    check("lang=fr" in page.url and page.get_attribute("html", "lang") == "fr" and "element=fire" in page.url,
          f"without JS: language switch ({page.url})")
    # The public site in French: its navigation and headings are French on purpose.
    click_nav(page, ".site-nav a:has-text('Portails')")
    check("lang=fr" in page.url and page.locator("h1").inner_text().strip().lower() == "portails", f"without JS: language lost ({page.url})")
    ctx.close()


def with_javascript(browser):
    """The page's script: the local time next to UTC, the countdowns."""
    ctx = browser.new_context(locale="en-US", timezone_id="Europe/Paris", **SIZES["1280"])
    page = ctx.new_page()
    page.goto(SITE + "/week", wait_until="networkidle")
    local = page.locator("time[data-local] + .local")
    check(local.count() >= 1 and "your time" in local.first.inner_text(), "with JS: local time missing next to the resets")
    value = page.inner_text(".route-head .plate-value").strip()
    check(re.fullmatch(r"(\d+d )?(\d+h )?\d+m", value), f"with JS: countdown {value!r}")
    ctx.close()


def conditional_and_timing(browser):
    """304 on If-None-Match; serving time of a kept page."""
    ctx = browser.new_context()
    for path in ("/", "/week", "/gates", "/units"):
        first = ctx.request.get(SITE + path)
        etag = first.headers.get("etag", "")
        again = ctx.request.get(SITE + path, headers={"If-None-Match": etag})
        check(again.status == 304 and again.headers.get("etag") == etag, f"{path}: If-None-Match -> {again.status}")
        times = []
        for _ in range(9):  # under the burst allowed per address
            start = time.perf_counter()
            r = ctx.request.get(SITE + path)
            times.append((time.perf_counter() - start) * 1000)
            check(r.status == 200, f"{path}: {r.status}")
        median = statistics.median(times)
        report["measures"][path] = {"median_ms": round(median, 1), "max_ms": round(max(times), 1), "bytes": len(first.body())}
        check(median < KEPT_MS, f"{path} kept: median {median:.1f} ms (bound {KEPT_MS:g} ms)")
        # The per-address bucket of the site refills with time and shows nothing to wait on:
        # a pause keeps the next page's timings free of 429 answers.
        time.sleep(1.2)
    robots = ctx.request.get(SITE + "/robots.txt")
    check(robots.text() == "User-agent: *\nDisallow: /\n", f"robots.txt: {robots.text()!r}")
    post = ctx.request.post(SITE + "/week", data="x=1")
    check(post.status == 405, f"POST /week: {post.status}")
    ctx.close()


def stage_state(page):
    """The stage of a unit sheet: what shows on it, and the scale of the sprite shown."""
    settle(page, ".unit-stage")  # the sprite's fade-in changes its apparent size
    return page.evaluate("""() => {
        const stage = document.querySelector('.unit-stage');
        const s = stage.getBoundingClientRect();
        const art = stage.querySelector(':scope > img');
        const shown = [...stage.querySelectorAll('.unit-sprite')].filter(e => getComputedStyle(e).display !== 'none');
        const img = shown.length === 1 ? shown[0].querySelector('img') : null;
        const r = img ? img.getBoundingClientRect() : null;
        return {
            stage: [s.width, s.height],
            inner: [stage.clientWidth, stage.clientHeight],
            art: !!art && getComputedStyle(art).display !== 'none',
            shown: shown.map(e => e.className.replace('unit-sprite ', '').split(' ')[0]),
            src: img ? img.currentSrc : '',
            loaded: !!img && img.complete && img.naturalWidth > 0,
            natural: img ? [img.naturalWidth, img.naturalHeight] : [0, 0],
            box: r ? [r.left - s.left, r.top - s.top, r.width, r.height] : [0, 0, 0, 0],
            scale: img && img.naturalWidth ? r.width / img.naturalWidth : 0,
            zoom: img ? parseFloat(getComputedStyle(img).zoom) || 1 : 1,
            rendering: img ? getComputedStyle(img).imageRendering : '',
        };
    }""")


def expected_zoom(stage_width, natural):
    """The integer scale expected in the "Battle" view (0: the sprite does not fit, it is shrunk)."""
    tier = max([t for t in STAGE_TIERS if t <= stage_width] or STAGE_TIERS[:1])
    room = int(tier * STAGE_INNER)
    return min(room // natural[0], room // natural[1], MAX_ZOOM)


def check_big(state, label, sequence):
    """"Battle" view: a single sprite, alone on the stage, at an integer scale, without smoothing."""
    check(not state["art"] and state["shown"] == [f"unit-sprite-{sequence}"] and state["loaded"], f"{label}: stage {state['art']}, {state['shown']}, loaded {state['loaded']}")
    # WebKit keeps the old reading of "zoom": for an enlarged element, it gives coordinates
    # from before the enlargement, which do not compare with those of the stage. There, the
    # applied scale is checked (computed zoom, image at its native size); the place of the
    # sprite is read on the screenshot.
    legacy = ENGINE == "webkit" and state["zoom"] != 1
    scale = state["scale"] * state["zoom"] if legacy else state["scale"]
    if not legacy:
        x, y, w, h = state["box"]
        check(x >= -0.5 and y >= -0.5 and x + w <= state["stage"][0] + 0.5 and y + h <= state["stage"][1] + 0.5, f"{label}: the sprite overflows the stage {state['box']} / {state['stage']}")
    zoom = expected_zoom(state["inner"][0], state["natural"])
    if zoom >= 1:
        check(abs(scale - zoom) < 0.01 and state["rendering"] == "pixelated",
              f"{label}: scale {scale:.3f} ({state['rendering']}), expected {zoom} for {state['natural']} in {state['inner'][0]} px")
    else:
        check(0.05 < scale < 1 and state["rendering"] == "auto", f"{label}: sprite too big, scale {scale:.3f} ({state['rendering']})")
    return zoom


def shot_hero(page, name):
    CAPTURED.add(id(page))
    path = os.path.join(OUT, f"{PREFIX}{engine_name(name)}.png")
    page.locator(".unit-hero").screenshot(path=path)
    report["pages"].append({"capture": os.path.basename(path), "url": page.url})
    print("capture", os.path.basename(path), flush=True)


def choose(page, group, value):
    """Clicks the label of a radio button (the button itself is transparent, on top)."""
    page.locator(f"label:has(#unit-{group}-{value})").click()


def wait_sprite(page, sequence):
    page.wait_for_function(
        """seq => { const i = document.querySelector('.unit-sprite-' + seq + ' img'); return i && i.complete && i.naturalWidth > 0; }""", arg=sequence)


def battle_units(ctx):
    """The units of BF_E2E_UNITS that the server knows and whose animation exists."""
    found = []
    for uid in UNITS:
        if ctx.request.get(f"{SITE}/units/{uid}").status == 200 and ctx.request.get(f"{SITE}/img/unit/{uid}-battle.png").status == 200:
            found.append(uid)
        else:
            note(f"unit {uid}: missing from the server or without animation")
    check(found, "no unit of BF_E2E_UNITS has a battle animation")
    return found


def battle(browser):
    """The battle sprite of a unit sheet, in each of its states."""
    probe = browser.new_context()
    units = battle_units(probe)
    if not units:
        probe.close()
        return
    measures = report["measures"].setdefault("animations", {})
    for uid in units:
        for kind in ("battle", "battle-still", "battle-atk", "battle-move"):
            url = f"{SITE}/img/unit/{uid}-{kind}.png"
            first = probe.request.get(url)
            if first.status != 200:
                check(kind == "battle-move" and first.status == 404, f"{url}: {first.status}")
                continue
            body, headers = first.body(), first.headers
            check(headers.get("content-type") == "image/png" and headers.get("cache-control") == "public, max-age=86400" and "set-cookie" not in headers
                  and re.fullmatch(r'"[0-9a-f]{16}"', headers.get("etag", "")), f"{url}: headers {headers}")
            check(body[:8] == b"\x89PNG\r\n\x1a\n", f"{url}: not a PNG")
            if kind in ("battle", "battle-atk"):
                check(b"acTL" in body and body.count(b"fcTL") > 1, f"{url}: not an animated PNG")
            if kind == "battle-still":
                check(b"acTL" not in body, f"{url}: the still image is animated")
            again = probe.request.get(url, headers={"If-None-Match": headers.get("etag", "")})
            check(again.status == 304, f"{url}: If-None-Match -> {again.status}")
            times = []
            for _ in range(5):
                start = time.perf_counter()
                probe.request.get(url)
                times.append((time.perf_counter() - start) * 1000)
            measures[f"{uid}-{kind}"] = {"bytes": len(body), "kept_median_ms": round(statistics.median(times), 1)}
    check(probe.request.get(f"{SITE}/img/unit/999999999-battle.png").status == 404, "animation of an unknown unit: no 404")
    check(probe.request.post(f"{SITE}/img/unit/{units[0]}-battle.png", data="x").status == 405, "POST on an animation: no 405")
    probe.close()

    # Each screen size, with JavaScript.
    for size, options in sizes().items():
        ctx = browser.new_context(locale="en-US", **options)
        for uid in units:
            label = f"sprite {uid} {size}"
            page = visit(ctx, size, f"battle-{uid}-page", f"/units/{uid}", ["Stats at max level"], 200, False)
            has_art = page.locator(".view-switch").count() == 1
            check(page.locator(".unit-visual").count() == 1 and page.locator(".unit-sprite-idle .px-anim img").count() == 1, f"{label}: sprite missing from the sheet")
            if not has_art:
                note(f"{label}: unit without illustration, the sprite fills the stage")
            if has_art and size == "375" and coarse_pointer(page):
                # The targets of the "Battle" view, before any screenshot: a screenshot of an
                # element taller than the viewport makes Chromium lose the touch pointer emulation.
                choose(page, "view", "battle")
                small = small_targets(page)
                check(not small, f"{label} battle: targets under 44 px: {small}")
                choose(page, "view", "art")
            state = stage_state(page)
            if has_art:
                # Laid on the illustration: bottom right, at its real size, without smoothing.
                x, y, w, h = state["box"]
                sw, sh = state["stage"]
                tier = max([t for t in STAGE_TIERS if t <= state["inner"][0]] or STAGE_TIERS[:1])
                fits = max(state["natural"]) <= int(tier * 0.46)
                check(state["art"] and state["shown"] == ["unit-sprite-idle"] and state["loaded"], f"{label}: illustration {state['art']}, sprites {state['shown']}")
                check(state["src"].endswith(f"/img/unit/{uid}-battle.png"), f"{label}: image {state['src']}")
                # At its real size, without smoothing; bigger than its share of the stage: shrunk and smoothed.
                check(abs(state["scale"] - 1) < 0.01 and state["rendering"] == "pixelated" if fits else state["scale"] < 1 and state["rendering"] == "auto",
                      f"{label}: small sprite at scale {state['scale']:.3f} ({state['rendering']})")
                check(x + w / 2 > sw / 2 and y + h / 2 > sh / 2 and x + w <= sw and y + h <= sh and w <= 0.47 * sw and h <= 0.47 * sh,
                      f"{label}: small sprite outside the bottom right corner {state['box']} / {state['stage']}")
                shot_hero(page, f"battle-{uid}-illustration-{size}")
                heights = page.evaluate("[...document.querySelectorAll('.view-opt span')].map(e => e.getBoundingClientRect().height)")
                check(len(heights) in (2, 3) and all(v >= 44 for v in heights), f"{label}: targets of the view choice {heights}")
                check(not page.locator(".seq-switch").is_visible(), f"{label}: sequence choice visible outside the Battle view")
                choose(page, "view", "battle")
                check(page.locator("#unit-view-battle").is_checked(), f"{label}: \"Battle\" not checked")
            zoom = check_big(stage_state(page), f"{label} battle", "idle")
            note(f"{label}: stage of {state['inner'][0]} px, sprite of {state['natural'][0]} x {state['natural'][1]}, scale {zoom}")
            no_horizontal_scroll(page, f"{label} battle")
            settle(page, ".unit-stage")  # the sprite's fade-in
            shot_hero(page, f"battle-{uid}-combat-{size}")
            if page.locator(".seq-switch").count():
                check(page.locator(".seq-switch").is_visible(), f"{label}: sequence choice hidden in the Battle view")
                heights = page.evaluate("[...document.querySelectorAll('.seq-opt span')].map(e => e.getBoundingClientRect().height)")
                check(all(v >= 44 for v in heights), f"{label}: targets of the sequence choice {heights}")
                for sequence in ("atk", "move"):
                    if not page.locator(f"#unit-seq-{sequence}").count():
                        continue
                    choose(page, "seq", sequence)
                    wait_sprite(page, sequence)
                    check_big(stage_state(page), f"{label} {sequence}", sequence)
                    no_horizontal_scroll(page, f"{label} {sequence}")
                    if sequence == "atk":
                        settle(page, ".unit-stage")
                        shot_hero(page, f"battle-{uid}-attack-{size}")
                choose(page, "seq", "idle")
                check_big(stage_state(page), f"{label} back to idle", "idle")
            if has_art:
                choose(page, "view", "art")
                state = stage_state(page)
                check(state["art"] and abs(state["scale"] - 1) < 0.01 or state["scale"] < 1, f"{label}: back to the illustration {state}")
            if size == "1280" and has_art:
                # With the keyboard: Tab reaches the view choice, the arrows change it.
                page.evaluate("document.activeElement && document.activeElement.blur()")
                page.keyboard.press("Home")
                reached = False
                for _ in range(80):
                    page.keyboard.press("Tab")
                    if page.evaluate("document.activeElement && document.activeElement.name === 'unit-view'"):
                        reached = True
                        break
                check(reached, f"{label}: the view choice is not reached with the keyboard")
                ring = page.evaluate("(() => { const s = getComputedStyle(document.activeElement.nextElementSibling); return [s.outlineStyle, s.outlineWidth]; })()")
                check(ring == ["solid", "3px"], f"{label}: focus ring {ring}")
                page.keyboard.press("ArrowRight")
                if page.locator("#unit-view-alt").count() and page.locator("#unit-view-alt").is_checked():  # Artwork, Alternate art, Battle
                    page.keyboard.press("ArrowRight")
                check(page.locator("#unit-view-battle").is_checked() and not stage_state(page)["art"], f"{label}: right arrow has no effect")
                page.keyboard.press("Tab")
                check(page.evaluate("document.activeElement && document.activeElement.name") == "unit-seq" or not page.locator(".seq-switch").count(),
                      f"{label}: the sequence choice does not follow the view choice with the keyboard")
                page.keyboard.press("ArrowRight")
                if page.locator("#unit-seq-atk").count():
                    wait_sprite(page, "atk")
                    check(stage_state(page)["shown"] == ["unit-sprite-atk"], f"{label}: sequence with the keyboard {stage_state(page)['shown']}")
                shot_hero(page, f"battle-{uid}-keyboard-{size}")
            page.close()
        ctx.close()

    uid = units[0]
    # In French, on a phone: the public site's French texts, asked for with ?lang=fr.
    ctx = browser.new_context(locale="fr-FR", **sizes()["375"])
    page = visit(ctx, "375", f"battle-{uid}-page", f"/units/{uid}?lang=fr", ["Illustration", "Combat"], 200, False, lang="fr")
    choose(page, "view", "battle")
    labels = page.locator(".seq-opt span").all_inner_texts()
    check(labels[:2] == ["Attente", "Attaque"], f"sequences in French: {labels}")
    check(page.locator(".unit-sprite-idle .px-anim img").get_attribute("alt").endswith("sprite de combat"), "alternative text of the sprite in French")
    no_horizontal_scroll(page, "sprite 375 (fr) battle")
    shot_hero(page, f"battle-{uid}-combat-375-fr")
    ctx.close()

    # Without JavaScript: the radio buttons and the CSS are enough.
    if ENGINE == "chromium":
        ctx = browser.new_context(java_script_enabled=False, locale="en-US", **sizes()["375"])
        page = ctx.new_page()
    else:
        # Firefox and WebKit: Playwright cannot measure anything in a page whose JavaScript is
        # off (the call never returns). So the site's scripts are cut there, not the engine's:
        # the page is the same, without our script.
        ctx = browser.new_context(locale="en-US", **sizes()["375"])
        page = ctx.new_page()
        page.route("**/static/js/**", lambda route: route.abort())
    page.goto(f"{SITE}/units/{uid}")
    wait_sprite(page, "idle")
    if page.locator(".view-switch").count():
        check(stage_state(page)["art"], "without JS: illustration missing at the start")
        choose(page, "view", "battle")
    check_big(stage_state(page), "without JS battle", "idle")
    if page.locator("#unit-seq-atk").count():
        choose(page, "seq", "atk")
        wait_sprite(page, "atk")
        check_big(stage_state(page), "without JS attack", "atk")
        choose(page, "seq", "idle")
    settle(page, ".unit-stage")
    shot_hero(page, f"battle-{uid}-nojs-375")
    if page.locator(".view-switch").count():
        choose(page, "view", "art")
        check(stage_state(page)["art"], "without JS: back to the illustration")
    ctx.close()

    # Reduced motion: the still image instead of the animation, no other sequence.
    ctx = browser.new_context(locale="en-US", reduced_motion="reduce", **sizes()["375"])
    page = ctx.new_page()
    page.goto(f"{SITE}/units/{uid}", wait_until="networkidle")
    state = stage_state(page)
    check(state["src"].endswith(f"/img/unit/{uid}-battle-still.png") and state["loaded"], f"reduced motion: image {state['src']}")
    requested = page.evaluate("performance.getEntriesByType('resource').map(e => e.name).filter(n => n.includes('-battle'))")
    check(all(n.endswith("-battle-still.png") for n in requested), f"reduced motion: animations requested {requested}")
    if page.locator(".view-switch").count():
        choose(page, "view", "battle")
    state = stage_state(page)
    check_big(state, "reduced motion battle", "idle")
    check(state["src"].endswith("-battle-still.png"), f"reduced motion: image {state['src']} in the Battle view")
    check(not page.locator(".seq-switch").is_visible(), "reduced motion: sequence choice visible")
    shot_hero(page, f"battle-{uid}-motion-reduced-375")
    ctx.close()

    # With JavaScript: the chosen view follows the visitor from one sheet to the next, in the tab.
    if len(units) > 1:
        ctx = browser.new_context(locale="en-US", **sizes()["1280"])
        page = ctx.new_page()
        page.goto(f"{SITE}/units/{units[0]}", wait_until="networkidle")
        if page.locator(".view-switch").count():
            choose(page, "view", "battle")
            page.goto(f"{SITE}/units/{units[1]}", wait_until="networkidle")
            if page.locator(".view-switch").count():
                check(page.locator("#unit-view-battle").is_checked() and not stage_state(page)["art"], "with JS: the Battle view is not kept from one sheet to the next")
                choose(page, "view", "art")
                page.goto(f"{SITE}/units/{units[0]}", wait_until="networkidle")
                check(page.locator("#unit-view-art").is_checked() and stage_state(page)["art"], "with JS: the return to the illustration is not kept")
        ctx.close()

    # A unit without animation: neither sprite nor choice, the sheet as before.
    ctx = browser.new_context(locale="en-US", **sizes()["1280"])
    page = ctx.new_page()
    plain = None
    for number in range(1, 8):
        page.goto(f"{SITE}/units?page={number}", wait_until="domcontentloaded")
        for href in page.evaluate("[...document.querySelectorAll('.unit-card a[href^=\"/units/\"]')].map(a => a.getAttribute('href'))"):
            if ctx.request.get(f"{SITE}/img/unit/{href.rsplit('/', 1)[1]}-battle.png").status == 404:
                plain = href
                break
        if plain:
            break
    if plain:
        page.goto(SITE + plain, wait_until="networkidle")
        check(page.locator(".unit-stage").count() == 1 and page.locator(".unit-sprite, .view-switch, .seq-switch").count() == 0,
              f"{plain}: sprite or view choice without animation files")
        shot_hero(page, "battle-sans-animation-1280")
        note(f"unit without animation: {plain}")
    else:
        note("no unit without animation in the first pages of the list")
    ctx.close()

    # axe-core in each state (separate context: the content policy forbids injecting a script).
    for size in ("375", "1280"):
        ctx = browser.new_context(locale="en-US", bypass_csp=True, **sizes()[size])
        for uid in units:
            page = ctx.new_page()
            page.goto(f"{SITE}/units/{uid}", wait_until="networkidle")
            run_axe(page, f"sprite {uid} {size} illustration")
            if page.locator(".view-switch").count():
                choose(page, "view", "battle")
                run_axe(page, f"sprite {uid} {size} battle")
            if page.locator("#unit-seq-atk").count():
                choose(page, "seq", "atk")
                wait_sprite(page, "atk")
                run_axe(page, f"sprite {uid} {size} attack")
            page.close()
        ctx.close()
    ctx = browser.new_context(locale="fr-FR", bypass_csp=True, **sizes()["375"])
    page = ctx.new_page()
    page.goto(f"{SITE}/units/{units[0]}?lang=fr", wait_until="networkidle")
    if page.locator(".view-switch").count():
        choose(page, "view", "battle")
    run_axe(page, f"sprite {units[0]} 375 (fr) battle")
    ctx.close()


def lone_cards(page):
    """The two-column grids whose last card, alone on its row, does not fill the row."""
    return page.evaluate("""() => {
        const bad = [];
        for (const grid of document.querySelectorAll('.gate-grid, .fact-grid, .reset-grid')) {
            const cards = [...grid.children].filter(e => e.getClientRects().length);
            if (cards.length < 2) continue;
            const rows = new Map();
            for (const c of cards) {
                const top = Math.round(c.getBoundingClientRect().top);
                rows.set(top, (rows.get(top) || 0) + 1);
            }
            const counts = [...rows.values()];
            const last = cards[cards.length - 1].getBoundingClientRect();
            const width = grid.getBoundingClientRect().width;
            if (counts[0] === 2 && counts[counts.length - 1] === 1 && last.width < width - 2)
                bad.push({grid: grid.className, cards: cards.length, card: Math.round(last.width), row: Math.round(width)});
        }
        return bad;
    }""")


def lone_card_spans(page):
    """How many two-column grids end with a card that fills its row."""
    return page.evaluate("""() => [...document.querySelectorAll('.gate-grid, .fact-grid, .reset-grid')].filter(grid => {
        const cards = [...grid.children].filter(e => e.getClientRects().length);
        if (cards.length < 3 || cards.length % 2 === 0) return false;
        const first = cards[0].getBoundingClientRect(), second = cards[1].getBoundingClientRect();
        const last = cards[cards.length - 1].getBoundingClientRect();
        return Math.round(first.top) === Math.round(second.top) && last.width >= grid.getBoundingClientRect().width - 2;
    }).length""")


def obtain(browser):
    """Daily tasks, captures and rewards, filters of the list; lone card at 768 px; canonical link."""
    # The daily tasks on /week, in English and in French, at each screen size.
    for size, options in SIZES.items():
        ctx = browser.new_context(locale="en-US", **options)
        page = visit(ctx, size, "get-week", "/week", ["Daily tasks", "Today's tasks", "Brave Points", "New tasks"], 200, False)
        tasks = page.locator("#daily .task-name").all_inner_texts()
        check(1 <= len(tasks) <= 3 and all(tasks), f"daily tasks {size}: {tasks}")
        check(page.locator("#daily .task-points").count() == len(tasks), f"daily tasks {size}: Brave Points of each task")
        countdown = page.locator("#daily .reset .countdown").get_attribute("datetime") or ""
        # The day starts at midnight in the server's time zone (intended deviation E44), and the
        # stack of the suite runs in UTC.
        check(countdown.endswith("T00:00:00Z"), f"daily tasks {size}: reset {countdown!r}")
        check(page.locator(".anchor-nav a[href='#daily']").count() == 1, f"daily tasks {size}: link of the in-page navigation")
        page.locator("#daily").scroll_into_view_if_needed()
        path = os.path.join(OUT, f"{PREFIX}get-tasks-{size}.png")
        page.locator("#daily").screenshot(path=path)
        report["pages"].append({"capture": os.path.basename(path), "url": page.url})
        if size == "1280":
            note(f"daily tasks: {tasks}, reset {countdown}")
        page.close()
        ctx.close()
    ctx = browser.new_context(locale="fr-FR", **SIZES["375"])
    page = visit(ctx, "375", "get-week", "/week?lang=fr", ["Tâches du jour", "Tâches d'aujourd'hui", "Nouvelles tâches"], 200, False, lang="fr")
    page.close()
    ctx.close()

    # A unit that is captured, one that is won: taken from the filtered list.
    probe = browser.new_context(locale="en-US", **SIZES["1280"])
    page = probe.new_page()
    found = {}
    for where, tag in (("capture", "Capture"), ("reward", "Reward")):
        page.goto(f"{SITE}/units?where={where}", wait_until="domcontentloaded")
        check(page.locator(f"form.filters input[name=where][value={where}]").is_checked(), f"filter {where}: not checked")
        cards = page.locator(".unit-card").count()
        check(cards > 0, f"filter {where}: no unit")
        tags = page.locator(".unit-card-where").all_inner_texts()
        check(any(tag in t for t in tags) or len(tags) == cards, f"filter {where}: tags {tags[:4]}")
        found[where] = page.locator(".unit-card a").first.get_attribute("href")
        note(f"filter {where}: {page.inner_text('.result-count')}, first unit {found[where]}")
        shot(page, f"get-list-{where}-1280")
    page.close()
    probe.close()
    for size, options in SIZES.items():
        ctx = browser.new_context(locale="en-US", **options)
        if found.get("capture"):
            page = visit(ctx, size, "get-capture", found["capture"], ["Where to get it", "Capture in a mission"], 200, True)
            rows = page.locator(".source-kind + .source-list .source").count()
            chances = page.locator(".source-kind + .source-list .source-chance").all_inner_texts()
            check(rows >= 1 and all(re.fullmatch(r"\d{1,3}%|×[\d,]+", c) for c in chances), f"captures {size}: {rows} rows, {chances[:6]}")
            # A capture links to the page of its mission, and to nothing else.
            links = page.locator(".source-kind:has-text('Capture in a mission') + .source-list a")
            hrefs = [links.nth(i).get_attribute("href") or "" for i in range(links.count())]
            check(len(hrefs) >= 1 and all(re.search(r"/missions/\d+", h) for h in hrefs), f"captures {size}: links {hrefs[:4]}")
            page.close()
        if found.get("reward"):
            page = visit(ctx, size, "get-reward", found["reward"], ["Where to get it", "Rewards"], 200, False)
            page.close()
        ctx.close()
    ctx = browser.new_context(locale="fr-FR", **SIZES["375"])
    if found.get("capture"):
        page = visit(ctx, "375", "get-capture", found["capture"] + "?lang=fr", ["Où l'obtenir", "Capture en mission"], 200, False, lang="fr")
        page.close()
    ctx.close()
    ctx = browser.new_context(locale="en-US", bypass_csp=True, **SIZES["375"])
    for name, path in (("week", "/week"), ("capture", found.get("capture")), ("reward", found.get("reward")), ("list", "/units?where=capture")):
        if path:
            page = ctx.new_page()
            page.goto(SITE + path, wait_until="networkidle")
            run_axe(page, f"obtain {name} 375")
            page.close()
    ctx.close()

    # At 768 px: a two-column grid does not leave its last card alone on half a row.
    ctx = browser.new_context(locale="en-US", **SIZES["768"])
    spans = 0
    for name, path in (("home", "/"), ("week", "/week"), ("gates", "/gates"), ("calendar", "/calendar"), ("status", "/status")):
        page = ctx.new_page()
        page.goto(SITE + path, wait_until="networkidle")
        bad = lone_cards(page)
        check(not bad, f"{name} 768: lone card on half a row {bad}")
        spans += lone_card_spans(page)
        no_horizontal_scroll(page, f"{name} 768 (lone card)")
        if name in ("home", "week"):
            shot(page, f"get-{name}-768", full=True)
        page.close()
    note(f"768 px: {spans} two-column grid(s) end with a card that fills its row")
    ctx.close()
    # At the other widths, nothing changes: no card stretched outside the two-column layout.
    for size in ("375", "1280"):
        ctx = browser.new_context(locale="en-US", **SIZES[size])
        page = ctx.new_page()
        page.goto(SITE + "/", wait_until="networkidle")
        check(not lone_cards(page), f"home {size}: lone card {lone_cards(page)}")
        page.close()
        ctx.close()

    # The canonical link: absolute, next to the hreflang links, only with a public address.
    ctx = browser.new_context(locale="en-US", **SIZES["1280"])
    page = ctx.new_page()
    for path in ("/", "/week", "/week?lang=fr", "/units?rarity=7&junk=1", "/gates"):
        page.goto(SITE + path, wait_until="domcontentloaded")
        links = page.evaluate("[...document.querySelectorAll('link[rel=canonical]')].map(l => l.getAttribute('href'))")
        if BASE_URL:
            want = BASE_URL + path.replace("&junk=1", "")
            check(links == [want], f"{path}: canonical link {links}, expected {want}")
            alt = page.evaluate("[...document.querySelectorAll('link[rel=alternate][hreflang]')].map(l => l.getAttribute('href'))")
            check(all(a.startswith(BASE_URL + "/") for a in alt), f"{path}: hreflang {alt}")
        else:
            check(links == [], f"{path}: canonical link without a public address {links}")
    page.goto(SITE + "/gates/999999999", wait_until="domcontentloaded")
    check(page.locator("link[rel=canonical]").count() == 0, "error page: canonical link")
    note("canonical link: " + (f"absolute under {BASE_URL}" if BASE_URL else "absent (BF_WEB_BASE_URL empty)"))
    ctx.close()


ROUTE_JS = """() => {
    const r = document.querySelector('.route');
    if (!r) return null;
    const line = getComputedStyle(r, '::after'), box = r.getBoundingClientRect();
    const today = r.querySelector('.stop[aria-current="date"]');
    const t = today ? today.getBoundingClientRect() : null;
    return {today: r.querySelectorAll('.stop[aria-current="date"]').length, isToday: !!today && today.classList.contains('today'),
            display: line.display, end: parseFloat(line.left) + parseFloat(line.width), scale: line.scale,
            centre: t ? t.left + t.width / 2 - box.left : null};
}"""


# The versus columns of the first row: box, the lean read from the computed clip-path, and the
# title's place (left from the column's edge, top on the page).
VERSUS_JS = """() => { const u = document.querySelector('.versus'); if (!u) return null;
    return [...u.children].map(v => { const b = v.getBoundingClientRect(), t = v.querySelector('.vs-title').getBoundingClientRect();
        const m = /polygon\\(([\\d.]+)px/.exec(getComputedStyle(v.querySelector('.vs-in')).clipPath);
        return {left: b.left, right: b.right, top: b.top, height: b.height, lean: m ? parseFloat(m[1]) : null,
                title: [Math.round(t.left - b.left), Math.round(t.top)]}; }); }"""
# Lists whose items sit side by side while a later item keeps a top margin the first one lacks
# (the "li + li" spacing of base.css reaching a row list).
ROW_LISTS_JS = """() => { const out = []; for (const l of document.querySelectorAll('ul, ol')) {
    const kids = [...l.children].filter(k => k.tagName === 'LI' && k.getBoundingClientRect().height > 0);
    if (kids.length < 2 || parseFloat(getComputedStyle(kids[0]).marginTop)) continue;
    const a = kids[0].getBoundingClientRect();
    for (const k of kids.slice(1)) { const b = k.getBoundingClientRect();
        if (parseFloat(getComputedStyle(k).marginTop) && Math.abs(b.left - a.left) > 4 && b.top < a.bottom - 2 && b.bottom > a.top + 2) {
            out.push(l.className || l.tagName); break; } } }
    return out; }"""


def versus_parallel(page, label):
    """The versus columns lean by one length, share their top and height and keep a constant gap
    between two edges, at rest, while each one is widened by the pointer and while each one has
    the keyboard focus; the title of the column under the pointer or the focus stays where it
    was at rest when the pool appears."""
    columns = page.locator(".versus >> nth=0").locator("> li")
    count = columns.count()
    rest = None
    for state in ["rest"] + [("hover", i) for i in range(count)] + [("focus", i) for i in range(count)]:
        page.mouse.move(2, 2)
        page.evaluate("document.activeElement && document.activeElement.blur()")
        if state != "rest":
            kind, i = state
            if kind == "hover":
                columns.nth(i).hover(position={"x": 120, "y": 160}, force=True)
            else:
                columns.nth(i).locator(".vs-link").focus()
        settle(page, ".versus")  # the widening and the pool's fade
        cols = page.evaluate(VERSUS_JS) or []
        if state == "rest":
            rest = cols
        elif rest and len(rest) == len(cols):
            moved = [a - b for a, b in zip(cols[state[1]]["title"], rest[state[1]]["title"])]
            check(max(map(abs, moved)) <= 1, f"{label}: title of column {state[1]} moves by {moved} ({state[0]})")
        leans = {c["lean"] for c in cols}
        ok = bool(cols) and None not in leans and len(leans) == 1
        ok = ok and len({round(c["top"]) for c in cols}) == 1 and len({round(c["height"]) for c in cols}) == 1
        if ok and len(cols) > 1:
            gaps = [cols[i + 1]["left"] + cols[i + 1]["lean"] - cols[i]["right"] for i in range(len(cols) - 1)]
            ok = max(gaps) - min(gaps) <= 1 and min(gaps) > 0
        check(ok, f"{label}: versus columns not parallel ({state}) {cols}")
    page.mouse.move(2, 2)


def row_lists(page, label):
    leaks = page.evaluate(ROW_LISTS_JS)
    check(not leaks, f"{label}: row lists whose first item is out of line (li + li): {leaks}")


def go(page, path, wait="load"):
    """page.goto that waits out the site's rate limiter (429) instead of failing, then checks that
    the page has its style sheet (a sheet edited during the run gets a new address while pages
    cached for a minute still name the old one: the page then shows unstyled)."""
    response = None
    for _ in range(10):
        response = page.goto(SITE + path, wait_until=wait)
        if response is None or response.status != 429:
            break
        # The limiter's bucket refills with time and the page shows nothing to wait on: the
        # pause is the one the server asks for.
        page.wait_for_timeout(1000 * int(response.headers.get("retry-after", "1")) + 200)
    styled = page.evaluate("() => [...document.styleSheets].some(s => s.href && s.href.includes('/public.'))")
    check(styled, f"{path}: the public style sheet did not load")
    return response


def route_drawn(page, label, line=True):
    """The route: one stop marked as today; on a wide screen the gold line, once drawn, ends at
    the centre of today's stop."""
    info = page.evaluate(ROUTE_JS)
    if not check(info is not None, f"{label}: no route"):
        return
    check(info["today"] == 1 and info["isToday"], f"{label}: today's stop {info}")
    if line and info["display"] != "none" and info["centre"] is not None and info["end"] > 0:
        check(abs(info["end"] - info["centre"]) <= 2 and info["scale"] in ("none", "1"), f"{label}: gold line {info}")


def redesign(browser):
    """Item 11: what the public redesign added."""
    # The battle hero: each HUD plate plays its unit's Brave Burst; the caption of that unit
    # shows. Without a party (home.party empty or fewer than three usable units), no HUD.
    ctx = browser.new_context(locale="en-US", **SIZES["1280"])
    page = ctx.new_page()
    go(page, "/", "networkidle")
    radios = page.locator(".hud input[name=bb]")
    count = radios.count()
    if count:
        check(page.locator(".battle.has-party .party").count() == 1 and 3 <= count <= 6, f"hero: {count} plates")
        check(page.locator(".call-wait").is_visible(), "hero: the waiting line is hidden before any plate is chosen")
        for i in range(count):
            radio = radios.nth(i)
            n = (radio.get_attribute("id") or "").removeprefix("bb-")
            # The radio is named by its plate's label ("unit, launch its Brave Burst, HP …").
            check(re.search(r'radio "[^"]+"', radio.aria_snapshot()), f"hero plate {n}: no accessible name ({radio.aria_snapshot()})")
            page.locator(f"label:has(#bb-{n})").click()
            wait_until(page, "n => getComputedStyle(document.querySelector('.call-bb.d-' + n)).display !== 'none'", n)
            check(radio.is_checked() and page.locator(f".call-bb.d-{n}").is_visible() and not page.locator(".call-wait").is_visible(),
                  f"hero plate {n}: the caption of its Brave Burst does not show")
            others = page.locator(f".call-bb:not(.d-{n}):visible").count()
            check(others == 0, f"hero plate {n}: {others} other caption(s) visible")
            if i == 0:
                settle(page, ".battle")  # the burst's animations end before the capture
                shot(page, "hero-burst-1280")
        # The keyboard: the plates are one radio group, the arrows move through them.
        radios.nth(0).focus()
        page.keyboard.press("ArrowRight")
        second = (radios.nth(1).get_attribute("id") or "").removeprefix("bb-")
        check(radios.nth(1).is_checked() and page.locator(f".call-bb.d-{second}").is_visible(), "hero: the arrow keys do not move to the next plate")
    else:
        check(page.locator(".battle.has-party, .hud, .burst").count() == 0 and page.locator("#hero-title").count() == 1,
              "hero without a party: party parts left")
        note("hero: no party on this stack (home.party empty or fewer than three usable units)")
    # The versus columns link to their gates; the route marks today.
    hrefs = page.evaluate("[...document.querySelectorAll('#gates .vs-link')].map(a => a.getAttribute('href'))")
    check(1 <= len(hrefs) <= 3 and all(re.fullmatch(r"/gates/\d+", h) for h in hrefs), f"home versus columns: {hrefs}")
    route_drawn(page, "home route", line=False)  # drawn as it scrolls into view
    row_lists(page, "/ 1280")
    if hrefs:
        page.click("#gates .vs-link >> nth=0")
        check(page.url.endswith(hrefs[0]) and page.locator(".gate-hero").count() == 1, f"versus column -> gate page ({page.url})")
        shot(page, "gate-hero-1280")
    page.close()
    ctx.close()

    # /week: the route first, today marked, the day links lead to the Vortex panels, the gold
    # line reaches today with motion, with reduced motion and without JavaScript.
    for mode, extra in (("motion", {}), ("reduced", {"reduced_motion": "reduce"}), ("nojs", {"java_script_enabled": False})):
        ctx = browser.new_context(locale="en-US", **SIZES["1280"], **extra)
        page = ctx.new_page()
        go(page, "/week", "load")
        settle(page, ".route")  # the gold line draws in 1.1 s after 0.2 s
        check(page.locator("main .route.route-lg").count() == 1, f"/week {mode}: no large route")
        route_drawn(page, f"/week route ({mode})")
        if mode == "motion":
            targets = page.evaluate("""() => [...document.querySelectorAll('.route a[href^="#vx-"]')].map(a => a.getAttribute('href'))
                .map(h => [h, !!document.getElementById(h.slice(1))])""")
            check(targets and all(ok for _, ok in targets), f"/week: day links without their Vortex panel {targets}")
            cols = page.evaluate("[...document.querySelectorAll('#gates .vs-link')].map(a => a.getAttribute('href'))")
            check(all(re.fullmatch(r"/gates/\d+", h) for h in cols), f"/week versus columns: {cols}")
            row_lists(page, "/week 1280")
            shot(page, "week-route-1280")
        page.close()
        ctx.close()

    # /gates: the showcase without a filter; with one, the featured matches come back as cards.
    ctx = browser.new_context(locale="en-US", **SIZES["1280"])
    page = ctx.new_page()
    go(page, "/gates", "load")
    showcase = page.locator("#featured .vs-link").count()
    check(showcase >= 1, "/gates: no featured showcase")
    if showcase:
        page.locator(".versus >> nth=0").scroll_into_view_if_needed()
        versus_parallel(page, "/gates 1280")
        page.locator(".versus >> nth=0").locator("> li").first.hover(position={"x": 120, "y": 160}, force=True)
        settle(page, ".versus")
        shot(page, "versus-hover-1280")
        page.mouse.move(2, 2)
    row_lists(page, "/gates 1280")
    title = page.locator("#featured .vs-link").first.inner_text().strip() if showcase else ""
    word = max(re.findall(r"[A-Za-z]{4,}", title) or ["Summon"], key=len)
    go(page, "/gates?q=" + word, "load")
    check(page.locator(".gate-showcase, .versus").count() == 0, f"/gates?q={word}: showcase kept with a filter")
    check(page.locator(".gate-card.is-featured .gate-title a").count() >= 1, f"/gates?q={word}: the featured matches are not shown as cards")
    row_lists(page, f"/gates?q={word} 1280")
    shot(page, "gates-filtered-1280")
    # The unit list's row lists; the unit page's hero, the compare page.
    go(page, "/units", "load")
    row_lists(page, "/units 1280")
    go(page, "/units/10017", "load")
    row_lists(page, "/units/10017 1280")
    if page.locator(".unit-hero").count():
        check(page.locator(".unit-stage").count() == 1 and page.locator(".stat-line").count() == 4, "unit hero: scene or stat bars missing")
    go(page, "/units/compare?id=10017&id=10011", "load")
    check(page.locator(".compare-unit").count() >= 2, f"compare: {page.locator('.compare-unit').count()} unit(s)")
    shot(page, "compare-1280")
    page.close()
    ctx.close()

    # Phone: the calendar as one block per week; the error page; no sideways scroll at 320 px.
    ctx = browser.new_context(locale="en-US", **SIZES["375"])
    page = ctx.new_page()
    go(page, "/calendar", "load")
    shape = page.evaluate("""() => { const tr = document.querySelector('.calendar tbody tr');
        return tr ? [getComputedStyle(tr).display, Math.round(tr.getBoundingClientRect().width)] : null; }""")
    check(shape and shape[0] != "table-row" and shape[1] >= 280, f"calendar 375: rows not shown as blocks {shape}")
    shot(page, "calendar-blocks-375")
    response = go(page, "/units/999999999", "load")
    check(response.status == 404 and page.locator(".sealed-door").count() == 1 and page.locator(".notice-ways a").count() >= 2,
          "error page: sealed door or ways back missing")
    shot(page, "error-sealed-door-375")
    page.close()
    ctx.close()
    ctx = browser.new_context(locale="en-US", viewport={"width": 320, "height": 640})
    page = ctx.new_page()
    for path in ("/", "/week", "/gates", "/units", "/units/10017", "/calendar", "/news", "/status", "/units/compare?id=10017&id=10011", "/gates/999999999"):
        go(page, path, "load")
        no_horizontal_scroll(page, f"{path} 320")
        row_lists(page, f"{path} 320")
    page.close()
    ctx.close()


# Item 12: guards of the review's fixes. The unit of the checks that need one.
UNIT = "/units/10017"


def main_pages(browser):
    """The site's main pages, a featured gate's included, and the bounties page when it is on."""
    ctx = browser.new_context()
    page = ctx.new_page()
    go(page, "/gates")
    gate = page.locator(".vs-link, .gate-title a").first.get_attribute("href")
    bounty = page.locator(".site-nav a[href='/bounty']").count() == 1
    ctx.close()
    return ["/", "/week", "/gates", gate, "/units", UNIT, "/calendar", "/news", "/status"] + (["/bounty"] if bounty else [])


def with_lang(path, lang):
    return path if lang == "en" else path + ("&" if "?" in path else "?") + "lang=" + lang


def rate_labels(browser, pages):
    """The rate of a versus column or a gate card says what it counts."""
    ctx = browser.new_context(**SIZES["1280"])
    page = ctx.new_page()
    for path, want in (("/", "per summon"), ("/gates", "per summon"), ("/gates?lang=fr", "par invocation")):
        go(page, path)
        labels = page.evaluate("""() => [...document.querySelectorAll('.vs-rate, .gate-rate')].filter(p => p.querySelector('b'))
            .map(p => (p.querySelector('.rate-per') || {textContent: ''}).textContent.trim())""")
        check(labels and all(t == want for t in labels), f"{path}: rate labels {labels[:4]}, expected {want!r}")
    ctx.close()


# The "·" separators that start a rendered line: nothing drawn before them on their line within
# their block (a flex or grid item counts as part of its container's line).
LEADING_DOTS_JS = r"""() => {
    const out = [];
    const block = (el) => { for (let e = el; e && e !== document.body; e = e.parentElement) {
        const d = getComputedStyle(e).display, p = e.parentElement ? getComputedStyle(e.parentElement).display : '';
        if (!d.startsWith('inline') && d !== 'contents' && !/flex|grid/.test(p)) return e; }
        return document.body; };
    const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
    for (let n; (n = walker.nextNode());) {
        for (let i = n.data.indexOf('·'); i >= 0; i = n.data.indexOf('·', i + 1)) {
            const r = document.createRange(); r.setStart(n, i); r.setEnd(n, i + 1);
            const dot = r.getBoundingClientRect();
            if (dot.width < 1 || !n.parentElement.checkVisibility({visibilityProperty: true})) continue;
            const before = document.createRange(); before.setStart(block(n.parentElement), 0); before.setEnd(n, i);
            const mid = dot.top + dot.height / 2;
            if (![...before.getClientRects()].some(b => b.width > 1 && b.top < mid && b.bottom > mid && b.right <= dot.left + 1))
                out.push((n.parentElement.className || n.parentElement.tagName) + ': ' + n.data.trim().slice(0, 50));
        }
    }
    return out;
}"""


def no_leading_dots(browser, pages):
    """No rendered line starts with a "·" separator, in either language, wide and narrow."""
    for width in (1280, 320):
        ctx = browser.new_context(viewport={"width": width, "height": 800})
        page = ctx.new_page()
        for path in ("/", "/week", pages[3], UNIT):
            for lang in ("en", "fr"):
                go(page, with_lang(path, lang))
                dots = page.evaluate(LEADING_DOTS_JS)
                check(not dots, f"{with_lang(path, lang)} {width}: lines starting with '·' {dots[:4]}")
        ctx.close()


# French spacing in the site's own texts: an ordinary space before : ; ? ! » or after « (the
# catalogue uses U+00A0 and U+202F). Game data (English fallbacks marked lang="en", names, lore,
# skills) is left out.
FRENCH_SPACING_JS = r"""() => {
    const data = '[lang]:not(html), script, style, .lore-quote, .skill, .unit-card-name, .unit-row-name, .compare-name, .vs-title, .gate-title, .plate-name, .call-bb b, .bounty-title, .bounty-facts dd';
    const out = [];
    const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
    for (let n; (n = walker.nextNode());) {
        const el = n.parentElement, t = n.data.replace(/[\t\n\r ]+/g, ' ');
        if (/ [:;?!»]|« /.test(t) && !el.closest(data) && el.checkVisibility()) out.push((el.className || el.tagName) + ': ' + t.trim().slice(0, 70));
    }
    return out;
}"""


def french_spacing(browser, pages):
    ctx = browser.new_context(locale="fr-FR", **SIZES["1280"])
    page = ctx.new_page()
    for path in pages + ["/units/compare?id=10017&id=10011", "/p/transfer", "/gates/999999999"]:
        go(page, with_lang(path, "fr"))
        bad = page.evaluate(FRENCH_SPACING_JS)
        check(not bad, f"{path} (fr): ordinary space around French punctuation {bad[:4]}")
    ctx.close()


# Time-based animations still running: [name, endless].
RUNNING_JS = """() => document.getAnimations().filter(a => a.playState === 'running' && a.timeline instanceof DocumentTimeline)
    .map(a => [a.animationName || a.transitionProperty || '?', a.effect.getComputedTiming().iterations === Infinity])"""
# Paused: every looping sprite hidden and its still frame shown.
STILLS_JS = """() => [...document.querySelectorAll('.px-anim')].map(p => !p.getClientRects().length
    && !!p.parentElement.querySelector(':scope > .px-still') && getComputedStyle(p.parentElement.querySelector(':scope > .px-still')).display !== 'none')"""


def pause_control(browser, pages):
    """WCAG 2.2.2: an endless animation still running 6 s after load only on a page that shows
    the "Pause animations" control (#calm); the control only where a battle sprite loops, hidden
    with reduced motion, reached and checked with the keyboard; checked, nothing runs, each
    looping sprite gives way to its still frame, and the choice follows to the next page."""
    ctx = browser.new_context(**SIZES["1280"])
    page = ctx.new_page()
    calm_pages = []
    for path in pages:
        go(page, path)
        # What runs 6 s after load is the criterion itself: there is no state to wait on.
        page.wait_for_timeout(6000)
        shown, looping = page.locator(".calm").is_visible(), page.locator(".px-anim").count() > 0
        check(shown == looping, f"{path}: pause control {'shown' if shown else 'hidden'}, {page.locator('.px-anim').count()} looping sprite(s)")
        endless = [name for name, forever in page.evaluate(RUNNING_JS) if forever]
        check(not endless or shown, f"{path}: endless animations without a pause control {endless}")
        if shown:
            calm_pages.append(path)
    check(calm_pages, "no page shows the pause control")
    for index, path in enumerate(calm_pages):
        go(page, path)
        calm = page.locator("#calm")
        if index == 0:
            check(not calm.is_checked(), f"{path}: pause control checked on a first visit")
            page.evaluate("document.activeElement && document.activeElement.blur()")
            for _ in range(30):
                page.keyboard.press("Tab")
                if page.evaluate("document.activeElement && document.activeElement.id") == "calm":
                    break
            check(page.evaluate("document.activeElement && document.activeElement.id") == "calm", f"{path}: pause control not reached with Tab")
            page.keyboard.press("Space")
        check(calm.is_checked(), f"{path}: pause control not checked" + (" with the keyboard" if index == 0 else " (choice not kept from the previous page)"))
        check(wait_until(page, f"() => !({RUNNING_JS})().length"), f"{path}: paused, still running {page.evaluate(RUNNING_JS)}")
        stills = page.evaluate(STILLS_JS)
        check(stills and all(stills), f"{path}: paused, looping sprites not replaced by their still frame {stills}")
    ctx.close()
    ctx = browser.new_context(reduced_motion="reduce", **SIZES["1280"])
    page = ctx.new_page()
    go(page, calm_pages[0] if calm_pages else "/")
    check(not page.locator(".calm").is_visible(), "reduced motion: pause control shown")
    ctx.close()


def long_server_name(browser, pages):
    """A 40-character server name, then a 24-letter word, in the header and the hero title: no
    sideways scroll, the navigation and the language switch inside the viewport, no letter cut."""
    ctx = browser.new_context(viewport={"width": 1280, "height": 800})
    page = ctx.new_page()
    for width in (320, 375, 1280):
        page.set_viewport_size({"width": width, "height": 800})
        for name in ("Grand Gaia Summoners Private Server Xyz!", "Summonerhallofgrandgaiax"):
            go(page, "/")
            r = page.evaluate("""(name) => {
                document.querySelector('.site-logo-name').textContent = name;
                const h = document.querySelector('#hero-title'), de = document.documentElement;
                h.textContent = name;
                const inside = s => { const r = document.querySelector(s).getBoundingClientRect();
                    return r.left >= -0.5 && r.top >= -0.5 && r.right <= innerWidth + 0.5 && r.bottom <= innerHeight + 0.5; };
                return {scroll: de.scrollWidth - de.clientWidth, nav: inside('.site-nav'), lang: inside('.lang-switch'),
                        title: [h.scrollWidth, h.clientWidth]}; }""", name)
            label = f"server name of {len(name)} characters at {width}"
            check(r["scroll"] <= 1 and r["nav"] and r["lang"], f"{label}: {r}")
            check(r["title"][0] <= r["title"][1] + 1, f"{label}: hero title cut {r['title']}")
    ctx.close()


def large_text(browser, pages):
    """Text at 200 % (the root size doubled through the CSSOM) at 320 px: no sideways scroll."""
    ctx = browser.new_context(viewport={"width": 320, "height": 640})
    page = ctx.new_page()
    for path in pages:
        go(page, path)
        page.evaluate("document.documentElement.style.fontSize = '200%'")
        no_horizontal_scroll(page, f"{path} 320 text 200 %")
    ctx.close()


# For each element of a choice: whether it is the chosen one, and its computed colours.
LOOKS_JS = """([sel, chosen]) => [...document.querySelectorAll(sel)].map(e => { const s = getComputedStyle(e);
    return [e.matches(chosen), [s.backgroundColor, s.color, s.outlineStyle, s.outlineColor, s.borderColor, s.boxShadow].join('|')]; })"""


def chosen_stands_out(page, selector, chosen, label):
    """The chosen element of a choice shares its colours with none of the others."""
    looks = page.evaluate(LOOKS_JS, [selector, chosen])
    picked = {look for on, look in looks if on}
    check(picked and not picked & {look for on, look in looks if not on}, f"forced colours: {label} not distinguishable {looks}")


def forced_colours(browser, pages):
    """Forced colours: the versus columns side by side without overlap; the chosen unit view and
    the chosen Cards/Table link look unlike the others."""
    ctx = browser.new_context(forced_colors="active", **SIZES["1280"])
    page = ctx.new_page()
    go(page, "/gates")
    cols = page.evaluate("() => [...document.querySelector('.versus').children].map(v => { const b = v.getBoundingClientRect(); return [b.left, b.right]; })")
    check(all(a[1] <= b[0] + 0.5 for a, b in zip(cols, cols[1:])), f"forced colours: versus columns overlap {cols}")
    go(page, UNIT)
    chosen_stands_out(page, ".view-opt input + span", "input:checked + span", "chosen unit view")
    go(page, "/units")
    chosen_stands_out(page, ".view-links a", "[aria-current]", "Cards/Table choice")
    ctx.close()


def site_routing(browser, pages):
    """A malformed site path gets the site's own 404 (no cookie), a trailing slash a 301 that keeps
    the query; a path of the game server keeps its answer."""
    ctx = browser.new_context()
    for path in ("/units/abc", "/p/"):
        r = ctx.request.get(SITE + path, max_redirects=0)
        header = 'class="site-header"' in r.text()
        check(r.status == 404 and header and "set-cookie" not in r.headers, f"{path}: {r.status}, site header {header}, cookie {'set-cookie' in r.headers}")
    for path, want in (("/week/?lang=fr", "/week?lang=fr"), ("/units/10017/?lang=fr", "/units/10017?lang=fr")):
        r = ctx.request.get(SITE + path, max_redirects=0)
        check(r.status == 301 and r.headers.get("location") == want, f"{path}: {r.status} to {r.headers.get('location')!r}, expected {want!r}")
    r = ctx.request.get(SITE + "/dls", max_redirects=0)
    check(r.status == 200 and "html" not in r.headers.get("content-type", ""), f"/dls: {r.status} {r.headers.get('content-type')!r}, not the game server's answer")
    ctx.close()


def markup(browser, pages):
    """aria-current on the navigation; lang="en" on untranslated game text; the search outcome
    first in the title; the render-blocking anchor; the compare headers; the rarity chips' names."""
    ctx = browser.new_context(**SIZES["1280"])
    page = ctx.new_page()
    for path, want in (("/units", "page"), (UNIT, "true")):
        go(page, path)
        current = page.evaluate("() => [...document.querySelectorAll('.site-nav a[aria-current]')].map(a => [a.getAttribute('href'), a.getAttribute('aria-current')])")
        check(current == [["/units", want]], f"{path}: navigation aria-current {current}, expected /units = {want!r}")
    check(page.locator('link[rel="expect"][href="#content"][blocking="render"]').count() == 1, f"{UNIT}: no render-blocking <link rel=expect>")
    go(page, with_lang(UNIT, "fr"))
    english = page.locator("main :is(.lore-quote, .skill-desc)[lang=en]").count()
    check(english >= 1, f"{UNIT} (fr): no lang=\"en\" on the untranslated lore or skills")
    go(page, "/units?q=vargas")
    check(re.match(r"\d+ units? found · ", page.title()), f"/units?q=vargas: title {page.title()!r}")
    go(page, "/units/compare?id=10017&id=10011")
    heads = page.evaluate("() => [...document.querySelectorAll('.compare-table thead th')].map(th => th.querySelectorAll('a').length === 1 && th.textContent.trim() === th.querySelector('a').textContent.trim())")
    check(heads and all(heads) and page.locator("tr.compare-meta").count() == 1, f"compare: column headers {heads}, meta row {page.locator('tr.compare-meta').count()}")
    for lang, name in (("en", "7 stars"), ("fr", "7 étoiles")):
        go(page, with_lang("/units", lang))
        # The name continues with the unit count, joined as the language writes it ("7 stars: 523",
        # "7 étoiles\u00a0: 523"): no space before an English colon.
        # (Playwright may hand the no-break space over as a plain one.)
        sep = ": " if lang == "en" else r"\s: "
        check(page.get_by_role("checkbox", name=re.compile("^" + re.escape(name) + sep + r"\d")).count() == 1, f"/units ({lang}): no rarity chip named {name + sep!r}<count>")
    go(page, with_lang("/week", "fr"))
    tasks = page.locator("p.task-desc:not(.task-note)")
    check(tasks.count() == 0 or tasks.count() == page.locator("p.task-desc[lang=en]:not(.task-note)").count(), "/week (fr): a daily task sentence without lang=\"en\"")
    ctx.close()


# The phone compare tray, with four units chosen on other pages: each chosen unit's avatar,
# its remove button not covered, at least three of them whole at 320 px, the bar and the tab bar
# under about a third of the screen.
TRAY_JS = """() => { const bar = document.querySelector('.compare-bar'), t = bar.querySelector('.pick-tray'), tr = t.getBoundingClientRect();
    const whole = [...t.children].filter(li => { const r = li.getBoundingClientRect(); return r.left >= tr.left - 0.5 && r.right <= tr.right + 0.5; }).length;
    const removes = [...t.querySelectorAll('.pick-remove')].map(a => { const b = a.getBoundingClientRect(); if (b.right > tr.right + 0.5) return 'scroll';
        const e = document.elementFromPoint(b.left + b.width / 2, b.top + b.height / 2); return e && e.closest('.pick-remove') === a && b.width >= 24 && b.height >= 24 ? 'ok' : 'covered'; });
    const tab = document.querySelector('.site-nav').getBoundingClientRect(), top = Math.min(bar.getBoundingClientRect().top, tab.top);
    return {picks: t.children.length, whole, removes, cover: (innerHeight - top) / innerHeight}; }"""


def phone_layout(browser, pages):
    """Phones and short screens: the compare tray, the header's height from page to page, the
    sort selects, the rate label under its figure."""
    picks = "/units?page=6&pick=10017&pick=20017&pick=30017&pick=50017"
    for w, h, lang in ((320, 568, "fr"), (375, 812, "en"), (812, 375, "fr")):
        ctx = browser.new_context(viewport={"width": w, "height": h}, device_scale_factor=1, is_mobile=w < 700, has_touch=True)
        page = ctx.new_page()
        go(page, with_lang(picks, lang))
        page.evaluate("window.scrollTo(0, 900)")
        r = page.evaluate(TRAY_JS)
        label = f"compare tray {w}x{h} ({lang})"
        check(r["picks"] == 4 and r["whole"] >= 3 and "covered" not in r["removes"], f"{label}: {r}")
        check(r["cover"] <= 0.36, f"{label}: the bar and the tab bar cover {r['cover']:.0%} of the screen")
        if w == 320:
            shot(page, "compare-tray-320-fr")
        ctx.close()
    for w in (320, 360, 375):
        ctx = browser.new_context(viewport={"width": w, "height": 740}, device_scale_factor=1, is_mobile=True, has_touch=True)
        page = ctx.new_page()
        heights = {}
        for path in ("/", "/units", UNIT):
            go(page, path)
            heights[path] = page.evaluate("() => [Math.round(document.querySelector('.site-header').getBoundingClientRect().height), Math.round(document.querySelector('.site-logo-name').getBoundingClientRect().height)]")
        check(len({v[0] for v in heights.values()}) == 1, f"header at {w}: heights differ from page to page {heights}")
        if w >= 360:
            check(all(v[1] < 26 for v in heights.values()), f"header at {w}: the name wraps {heights}")
        if w == 320:
            for lang in ("en", "fr"):
                go(page, with_lang("/units", lang))
                cut = page.evaluate("""() => [...document.querySelectorAll('.filters-foot select')].flatMap(s => { const cs = getComputedStyle(s), c = document.createElement('canvas').getContext('2d');
                    c.font = cs.fontWeight + ' ' + cs.fontSize + ' ' + cs.fontFamily; const room = s.clientWidth - parseFloat(cs.paddingLeft) - parseFloat(cs.paddingRight);
                    return [...s.options].filter(o => c.measureText(o.text).width > room).map(o => o.text); })""")
                check(not cut, f"/units at 320 ({lang}): sort options cut {cut}")
        ctx.close()
    ctx = browser.new_context(**SIZES["1280"])
    page = ctx.new_page()
    for lang in ("en", "fr"):
        go(page, with_lang("/gates", lang))
        below = page.evaluate("""() => [...document.querySelectorAll('.vs-rate, .gate-rate')].filter(p => p.querySelector('b') && p.querySelector('.rate-per'))
            .map(p => p.querySelector('.rate-per').getBoundingClientRect().top >= p.querySelector('b').getBoundingClientRect().bottom - 2)""")
        check(below and all(below), f"/gates ({lang}): a rate label beside its figure {below}")
    ctx.close()


def filter_without_transition(browser, pages):
    """A filter change on /units keeps the same page: no view transition; a card opening its unit
    page still has one (which shows that the probe sees them)."""
    ctx = browser.new_context(**SIZES["1280"])
    ctx.add_init_script("addEventListener('pagereveal', e => { window.revealedWithTransition = !!e.viewTransition; })")
    page = ctx.new_page()
    go(page, "/units")
    if not page.evaluate("'onpageswap' in window && 'onpagereveal' in window"):
        note("view transitions: the engine has no pageswap/pagereveal, not checked")
        ctx.close()
        return
    page.click(".unit-card a >> nth=0")
    page.wait_for_load_state()
    check(page.evaluate("window.revealedWithTransition") is True, f"card -> unit page: no view transition ({page.url})")
    go(page, "/units")
    page.check("input[name=element][value=fire]", force=True)
    page.click("form.filters button[type=submit]")
    page.wait_for_load_state()
    check("element=fire" in page.url and page.evaluate("window.revealedWithTransition") is False, f"filter change: view transition played ({page.url})")
    ctx.close()


# An artwork drawn smaller than its file: when the page offers downscaled copies (srcset) and
# one is as high as the drawn image (its layout height, before any transform), the image loaded
# at 1x is a copy, never the full file.
ART_JS = """sel => [...document.querySelectorAll(sel)].map(i => ({src: i.currentSrc.replace(location.origin, ''), h: i.offsetHeight,
    nh: i.naturalHeight, set: i.getAttribute('srcset') || '', done: i.complete && i.naturalWidth > 0, lazy: i.loading,
    fp: i.getAttribute('fetchpriority')}))"""
SMALL_ART = re.compile(r"/img/unit/\d+-full-(480|720)\.png$")
FULL_ART = re.compile(r"/img/unit/\d+-full\.png$")


def artwork_variants(browser, pages):
    """The versus columns, the gate page's artwork and the Brave Burst cut-in: an artwork taller
    than 480 px offers its downscaled copies (srcset); at 1x a copy is loaded wherever one is as
    high as the drawn image, at 2x the file loaded is never smaller than the drawn image; the
    cut-in never offers the full file when it has the 720 copy, and on a touch screen the first
    plate's is fetched after the page; the first /gates row is fetched at once, its first column first."""
    seen = 0
    for dpr in (1, 2):
        # 1280 x 720: at 900 px high the cut-in is drawn about 870 px high.
        ctx = browser.new_context(viewport={"width": 1280, "height": 720}, device_scale_factor=dpr)
        page = ctx.new_page()
        for path, sel in (("/", "#gates .vs-art"), ("/gates", ".vs-art"), (pages[3], ".gh-art")):
            go(page, path)
            page.locator(sel).first.scroll_into_view_if_needed()
            wait_until(page, "sel => [...document.querySelectorAll(sel)].filter(i => i.getBoundingClientRect().top < innerHeight).every(i => i.complete)", sel)
            for i, art in enumerate(page.evaluate(ART_JS, sel)):
                if not art["done"]:
                    continue
                seen += 1
                what = f"{path} at {dpr}x: {sel} {i + 1} ({art['src']}, {art['nh']} px high, drawn {art['h']})"
                check(art["set"] or art["nh"] <= 480, f"{what}: taller than 480 px and no srcset")
                if dpr == 1 and art["set"] and art["h"] <= 720:
                    check(SMALL_ART.search(art["src"]), f"{what}: not a downscaled copy")
                copy = SMALL_ART.search(art["src"])
                if dpr == 2 and copy:  # naturalHeight is divided by the density srcset picked: the copy's own height
                    check(int(copy.group(1)) >= art["h"] * 2 - 2, f"{what}: a copy smaller than the drawn image")
            if path == "/gates" and dpr == 1:
                arts = page.evaluate(ART_JS, "#featured .versus-rows > .versus:first-child .vs-art")
                check(arts and arts[0]["fp"] == "high" and all(a["lazy"] != "lazy" for a in arts),
                      f"/gates: the first row's artwork is lazy or not fetched first ({arts})")
        go(page, "/", "networkidle")
        if page.locator(".hud label").count():
            page.locator(".hud label").first.click()
            wait_until(page, "() => { const i = document.querySelector('.cutin.c-1 img'); return !i || i.complete; }")
            for art in page.evaluate(ART_JS, ".cutin img"):
                check("-720.png" not in art["set"] or not FULL_ART.search(art["set"].split(", ")[-1].split(" ")[0]),
                      f"/: a Brave Burst cut-in offers the full file next to its 720 copy ({art['set']})")
            cut = page.evaluate(ART_JS, ".cutin.c-1 img")
            if cut and cut[0]["set"] and cut[0]["done"]:
                seen += 1
                check(SMALL_ART.search(cut[0]["src"]), f"/ at {dpr}x: the Brave Burst cut-in loaded {cut[0]['src']}, not a downscaled copy")
        ctx.close()
    # A touch gives no warning before the tap: on a touch screen the first plate's cut-in is
    # fetched once the page has loaded, without a tap.
    ctx = browser.new_context(viewport={"width": 375, "height": 812}, device_scale_factor=3, is_mobile=True, has_touch=True)
    page = ctx.new_page()
    go(page, "/", "networkidle")
    if page.locator(".cutin.c-1 img").count():
        wait_until(page, "() => document.querySelector('.cutin.c-1 img').complete")
        cut = page.evaluate(ART_JS, ".cutin.c-1 img")[0]
        check(cut["done"] and SMALL_ART.search(cut["src"] or ""), f"/ on a touch screen: the first plate's cut-in not fetched after the page ({cut})")
    ctx.close()
    if not seen:
        note("artwork copies: no artwork on these pages, nothing to check")


def bounty_page(browser, pages):
    """When the bounties page is on: its seventh header entry keeps the header on one row, the
    default wordmark on one line and the header at its 72 px from 900 to 1400 px (every 20 px), in
    both languages, on pages with and without the pause control; the page is the
    current entry; on a phone it is not a tab but a footer link; its counters never start a line
    with a dot; its "List as plain text" links are named after their tile."""
    if "/bounty" not in pages:
        note("bounties page off: its guard skipped")
        return
    ctx = browser.new_context(viewport={"width": 1280, "height": 800})
    page = ctx.new_page()
    for path in ("/", "/week", UNIT, "/bounty"):
        for lang in ("en", "fr"):
            page.set_viewport_size({"width": 1280, "height": 800})
            go(page, with_lang(path, lang))
            for width in range(900, 1401, 20):
                page.set_viewport_size({"width": width, "height": 800})
                r = page.evaluate("""() => { const name = document.querySelector('.site-logo-name');
                    return {rows: new Set([...document.querySelectorAll('.site-nav li')].map(l => Math.round(l.getBoundingClientRect().top))).size,
                    logo: Math.round(name.getBoundingClientRect().height / parseFloat(getComputedStyle(name).lineHeight)),
                    header: Math.round(document.querySelector('.site-header').getBoundingClientRect().height),
                    scroll: document.documentElement.scrollWidth - document.documentElement.clientWidth}; }""")
                check(r["rows"] == 1 and r["logo"] == 1 and r["header"] == 72 and r["scroll"] <= 1,
                      f"{with_lang(path, lang)} {width}: header with the bounties entry {r}")
    go(page, "/bounty?lang=fr")
    check(page.locator(".site-nav a[aria-current=page][href='/bounty?lang=fr']").count() == 1, "/bounty: not the current entry")
    names = page.evaluate("() => [...document.querySelectorAll('#auto .more-link')].map(a => a.textContent.replace(/[ \\t\\n\\r]+/g, ' ').trim())")
    check(all(n.startswith("Liste en texte brut\u00a0: ") for n in names), f"/bounty (fr): plain-text list links {names}")
    ctx.close()
    ctx = browser.new_context(**SIZES["375"])
    page = ctx.new_page()
    go(page, "/bounty")
    check(page.locator(".site-nav a[href='/bounty']").is_hidden() and page.locator(".site-footer a[href='/bounty']").count() == 1,
          "/bounty 375: the page should be a footer link, not a tab")
    ctx.close()
    for width in (1280, 320):
        ctx = browser.new_context(viewport={"width": width, "height": 800})
        page = ctx.new_page()
        for lang in ("en", "fr"):
            go(page, with_lang("/bounty", lang))
            dots = page.evaluate(LEADING_DOTS_JS)
            check(not dots, f"/bounty {lang} {width}: lines starting with '·' {dots[:4]}")
        ctx.close()


def review_guards(browser):
    """Item 12."""
    pages = main_pages(browser)
    for guard in (rate_labels, no_leading_dots, french_spacing, pause_control, long_server_name, large_text,
                  forced_colours, site_routing, markup, phone_layout, filter_without_transition, artwork_variants, bounty_page):
        guard(browser, pages)


def finish():
    with open(os.path.join(OUT, f"{PREFIX}report.json"), "w", encoding="utf-8") as f:
        json.dump(report, f, ensure_ascii=False, indent=2)
    print(f"{len(report['pages'])} screenshots, {len(failures)} failure(s)", flush=True)
    return 1 if failures else 0


def battles(pw):
    """Item 8 under each requested engine."""
    global ENGINE
    for name in BROWSERS:
        ENGINE = name
        browser = getattr(pw, name).launch()
        note(f"engine {name} {browser.version}")
        battle(browser)
        browser.close()
    ENGINE = "chromium"


def main():
    os.makedirs(OUT, exist_ok=True)
    if ONLY == "battle":
        with sync_playwright() as pw:
            battles(pw)
        return finish()
    if ONLY == "obtain":
        with sync_playwright() as pw:
            browser = pw.chromium.launch()
            obtain(browser)
            browser.close()
        return finish()
    if ONLY == "redesign":
        with sync_playwright() as pw:
            browser = pw.chromium.launch()
            redesign(browser)
            review_guards(browser)
            browser.close()
        return finish()
    with sync_playwright() as pw:
        browser = pw.chromium.launch()
        probe = browser.new_context()
        gate, fixed, unit = discover(probe)
        probe.close()
        note(f"gate {gate}, fixed gate {fixed}, unit {unit}")
        pages = [
            ("home", "/", ["This week", "How to play", "Online"], 200, True),
            ("week", "/week", ["Featured gates", "Vortex", "Daily tasks", "Resets", "Next week"], 200, True),
            ("calendar", "/calendar", ["Calendar", "this week", "Frontier Hunter cycle"], 200, True),
            ("gates", "/gates", ["Gates"], 200, True),
            ("gate", gate, ["Rates by rarity", "Every unit and its chance"], 200, True),
            ("gate-fixed", fixed, ["Every unit and its chance"], 200, False),
            ("units", "/units", ["Units", "Element", "Rarity", "More filters"], 200, True),
            ("units-filters", "/units?element=fire&rarity=8&rarity=7&where=summon&sort=atk", ["Units"], 200, False),
            ("units-empty", "/units?q=zzzzzz", ["No unit matches"], 200, False),
            ("unit", unit, ["Stats at max level", "Where to get it", "Skills"], 200, True),
            ("news", "/news", ["News"], 200, False),
            ("status", "/status", ["Server status", "Registered summoners", "Version"], 200, False),
            ("page-free", "/p/transfer", ["Account transfer"], 200, False),
            ("not-found", "/gates/999999999", ["Page not found"], 404, False),
        ]
        for size, options in SIZES.items():
            ctx = browser.new_context(locale="en-US", **options)
            for name, path, wants, status, full in pages:
                page = visit(ctx, size, name, path, wants, status, full)
                if name == "home":
                    navigation(page, size)
                    shot(page, f"home-top-{size}")
                page.close()
            ctx.close()

        # In French (the public site's French texts, asked for with ?lang=fr): the key pages,
        # phone and wide screen.
        french = [
            ("home", "/?lang=fr", ["Cette semaine", "Comment jouer", "En ligne"], True),
            ("week", "/week?lang=fr", ["Portails vedettes", "Réinitialisations", "Semaine prochaine"], True),
            ("gate", gate + "?lang=fr", ["Taux par rareté", "Chaque unité et sa chance"], False),
            ("units", "/units?lang=fr", ["Unités", "Élément", "Rareté"], False),
            ("unit", unit + "?lang=fr", ["Statistiques au niveau max", "Où l'obtenir", "Compétences"], True),
            ("calendar", "/calendar?lang=fr", ["Calendrier", "cette semaine"], False),
        ]
        for size in ("375", "1280"):
            ctx = browser.new_context(locale="fr-FR", **SIZES[size])
            for name, path, wants, full in french:
                page = visit(ctx, size, name, path, wants, 200, full, lang="fr")
                lost = page.evaluate("""() => [...document.querySelectorAll('a[href^="/"]')].map(a => a.getAttribute('href'))
                    .filter(h => !h.includes('lang=fr') && !h.startsWith('/static/') && !h.startsWith('/img/'))""")
                switch = page.locator(".lang-switch a[lang=en]").get_attribute("href")
                check(all(h == switch for h in lost), f"{name} {size} (fr): links that lose the language {lost[:4]}")
                page.close()
            ctx.close()

        without_javascript(browser)
        with_javascript(browser)

        # axe-core: the content policy forbids injecting a script, hence a separate context.
        for size in ("375", "1280"):
            ctx = browser.new_context(locale="en-US", bypass_csp=True, **SIZES[size])
            for name, path, _, status, _ in pages:
                page = ctx.new_page()
                page.goto(SITE + path, wait_until="networkidle")
                run_axe(page, f"{name} {size}")
                page.close()
            ctx.close()
        ctx = browser.new_context(locale="fr-FR", bypass_csp=True, **SIZES["375"])
        for name, path, _, _ in french:
            page = ctx.new_page()
            page.goto(SITE + path, wait_until="networkidle")
            run_axe(page, f"{name} 375 (fr)")
            page.close()
        ctx.close()

        conditional_and_timing(browser)
        obtain(browser)
        redesign(browser)
        review_guards(browser)
        browser.close()
        battles(pw)
    return finish()


if __name__ == "__main__":
    sys.exit(main())
