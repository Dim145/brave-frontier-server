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
     (absolute with BF_E2E_BASE_URL, absent otherwise).

Variables: BF_E2E_HOST, BF_E2E_PREFIX (w12-), BF_E2E_OUT (/out), and, passed through by
scripts/web-e2e.sh: BF_E2E_UNITS (the units of item 8; default "860978,10017,20956": two
Omni units and the widest sprite; a unit the server lacks is skipped), BF_E2E_ONLY
("battle": item 8 only; "obtain": items 9 and 10 only), BF_E2E_BROWSERS (the engines of
item 8, default "chromium"; "chromium,firefox,webkit") and BF_E2E_BASE_URL (the public
address given to the stack by BF_WEB_BASE_URL, "" otherwise).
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
        page.wait_for_load_state("networkidle")
        page.screenshot(path=path)
        page.set_viewport_size(size)
    else:
        page.screenshot(path=path)
    report["pages"].append({"capture": os.path.basename(path), "url": page.url})
    print("capture", os.path.basename(path), flush=True)


def no_horizontal_scroll(page, label):
    width = page.evaluate("document.documentElement.scrollWidth - document.documentElement.clientWidth")
    check(width <= 1, f"{label}: horizontal scrolling of {width} px")


def run_axe(page, label):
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
        check(info["labels"] == ["Home", "This week", "Calendar", "Gates", "Units", "News"], f"navigation {size}: {info['labels']}")
    else:
        check(info["position"] == "fixed" and abs(info["bottom"] - info["height"]) <= 1, f"tab bar {size}: {info}")
        check(info["labels"] == ["Home", "This week", "Gates", "Units", "News"], f"tab bar {size}: {info['labels']}")
        check(all(h >= 44 for h in info["heights"]), f"tab bar {size}: heights {info['heights']}")
    report["notes"].append(f"navigation {size}: {info['position']}, {info['labels']}")


def discover(ctx):
    """A featured gate, a fixed gate and a unit of the server, read on the pages."""
    page = ctx.new_page()
    page.goto(SITE + "/gates", wait_until="domcontentloaded")
    featured = page.locator("#featured .gate-title a").first.get_attribute("href") if page.locator("#featured").count() else None
    fixed = page.locator("#open .gate-title a").first.get_attribute("href") if page.locator("#open").count() else None
    gate = featured or fixed or page.locator(".gate-title a").first.get_attribute("href")
    page.goto(SITE + gate, wait_until="domcontentloaded")
    unit = page.locator(".unit-row-name[href]").first.get_attribute("href")
    page.close()
    return gate, fixed or gate, unit


def without_javascript(browser):
    """The site without JavaScript, on a phone: everything is reached through links and a form."""
    ctx = browser.new_context(java_script_enabled=False, locale="en-US", **SIZES["375"])
    page = ctx.new_page()
    page.goto(SITE + "/")
    check(re.search(r"\d+[dhm]", page.inner_text(".seal-value") or ""), "without JS: countdown rendered by the server")
    check("UTC" in page.inner_text(".seal-when"), "without JS: the reset in UTC")
    check(page.locator(".local").count() == 0, "without JS: local time added")
    page.click(".site-nav a:has-text('This week')")
    check(page.url.endswith("/week") and page.locator("h1").inner_text().strip().lower() == "this week", f"without JS: week ({page.url})")
    shot(page, "nojs-week-375")
    if page.locator("#gates .gate-title a").count():
        page.click("#gates .gate-title a >> nth=0")
        check("/gates/" in page.url and page.locator(".rarity-group").count() > 0, f"without JS: gate ({page.url})")
        page.click(".unit-row-name[href] >> nth=0")
        check("/units/" in page.url and page.locator(".stat-line").count() == 4, f"without JS: unit sheet ({page.url})")
        shot(page, "nojs-unit-375")
    page.click(".site-nav a:has-text('Units')")
    total = page.inner_text(".result-count")
    page.fill("#q", "vargas")
    page.press("#q", "Enter")
    check("q=vargas" in page.url and page.locator(".unit-card").count() > 0, f"without JS: search ({page.url})")
    check(all("vargas" in n.lower() for n in page.locator(".unit-card-name").all_inner_texts()), "without JS: search results")
    shot(page, "nojs-search-375")
    page.click("a:has-text('Reset')")
    page.check("input[name=element][value=fire]", force=True)
    page.check("input[name=rarity][value='7']", force=True)
    page.select_option("#sort", "atk")
    page.click("button[type=submit]")
    check("element=fire" in page.url and "rarity=7" in page.url and "sort=atk" in page.url, f"without JS: filters ({page.url})")
    check(page.inner_text(".result-count") != total, "without JS: the filtered list has the same count")
    check(page.locator("form.filters input[name=element][value=fire]").is_checked(), "without JS: filter not kept")
    shot(page, "nojs-filters-375")
    if page.locator(".pagination a[rel=next]").count():
        page.click(".pagination a[rel=next]")
        check("page=2" in page.url and "element=fire" in page.url, f"without JS: next page ({page.url})")
    page.click(".lang-switch a[lang=fr]")
    check("lang=fr" in page.url and page.get_attribute("html", "lang") == "fr" and "element=fire" in page.url,
          f"without JS: language switch ({page.url})")
    # The public site in French: its navigation and headings are French on purpose.
    page.click(".site-nav a:has-text('Portails')")
    check("lang=fr" in page.url and page.locator("h1").inner_text().strip().lower() == "portails", f"without JS: language lost ({page.url})")
    ctx.close()


def with_javascript(browser):
    """The page's script: the local time next to UTC, the countdowns."""
    ctx = browser.new_context(locale="en-US", timezone_id="Europe/Paris", **SIZES["1280"])
    page = ctx.new_page()
    page.goto(SITE + "/week", wait_until="networkidle")
    local = page.locator(".seal-when .local")
    check(local.count() == 1 and "your time" in local.inner_text(), "with JS: local time missing from the seal")
    check(re.fullmatch(r"(\d+d )?(\d+h )?\d+m", page.inner_text(".seal-value").strip()), f"with JS: countdown {page.inner_text('.seal-value')!r}")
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
        check(median < 50, f"{path} kept: median {median:.1f} ms")
        time.sleep(1.2)
    robots = ctx.request.get(SITE + "/robots.txt")
    check(robots.text() == "User-agent: *\nDisallow: /\n", f"robots.txt: {robots.text()!r}")
    post = ctx.request.post(SITE + "/week", data="x=1")
    check(post.status == 405, f"POST /week: {post.status}")
    ctx.close()


def stage_state(page):
    """The stage of a unit sheet: what shows on it, and the scale of the sprite shown."""
    return page.evaluate("""async () => {
        const stage = document.querySelector('.unit-stage');
        // the sprite's fade-in changes its apparent size: let it finish
        await Promise.all(stage.getAnimations({subtree: true}).map(a => a.finished.catch(() => null)));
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
            check(page.locator(".unit-visual").count() == 1 and page.locator(".unit-sprite-idle img").count() == 1, f"{label}: sprite missing from the sheet")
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
                check(len(heights) == 2 and all(v >= 44 for v in heights), f"{label}: targets of the view choice {heights}")
                check(not page.locator(".seq-switch").is_visible(), f"{label}: sequence choice visible outside the Battle view")
                choose(page, "view", "battle")
                check(page.locator("#unit-view-battle").is_checked(), f"{label}: \"Battle\" not checked")
            zoom = check_big(stage_state(page), f"{label} battle", "idle")
            note(f"{label}: stage of {state['inner'][0]} px, sprite of {state['natural'][0]} x {state['natural'][1]}, scale {zoom}")
            no_horizontal_scroll(page, f"{label} battle")
            page.wait_for_timeout(250)  # the sprite's fade-in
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
                        page.wait_for_timeout(250)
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
    check(page.locator(".unit-sprite-idle img").get_attribute("alt").endswith("sprite de combat"), "alternative text of the sprite in French")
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
    page.wait_for_timeout(250)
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
        check(page.locator(".unit-stage").count() == 1 and page.locator(".unit-visual, .unit-sprite, .view-switch, .seq-switch").count() == 0,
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
                page.wait_for_timeout(250)
                run_axe(page, f"sprite {uid} {size} battle")
            if page.locator("#unit-seq-atk").count():
                choose(page, "seq", "atk")
                wait_sprite(page, "atk")
                page.wait_for_timeout(250)
                run_axe(page, f"sprite {uid} {size} attack")
            page.close()
        ctx.close()
    ctx = browser.new_context(locale="fr-FR", bypass_csp=True, **sizes()["375"])
    page = ctx.new_page()
    page.goto(f"{SITE}/units/{units[0]}?lang=fr", wait_until="networkidle")
    if page.locator(".view-switch").count():
        choose(page, "view", "battle")
        page.wait_for_timeout(250)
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
            # Since batch 132b a capture links to the page of its mission, and to nothing else.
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
            ("week", "/week?lang=fr", ["Portails vedettes", "Bascules", "Semaine prochaine"], True),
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
        browser.close()
        battles(pw)
    return finish()


if __name__ == "__main__":
    sys.exit(main())
