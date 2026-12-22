"""Browser test of batch 135 (image picker, icon sent in the workshop), Playwright in a container.

Run by scripts/web-e2e.sh (BF_E2E_SCRIPT=docker/e2e/batch135.py) in the pinned Playwright
image, on the Docker network of a fresh stack ("admin" account never logged in, empty
overlay: the workshop writes in the test stack, never in bf-dev). A local TCP relay presents
the admin to the browser as an SSH tunnel (127.0.0.1:9091), like docker/e2e/w7.py.

Flow:
  1. login with the initial account, forced change;
  2. Gates › new gate: the image picker of the button (window, search as you
     type, keyboard), the chosen image and its preview; a missing name: the warning;
  3. Shop: the image and the icon of an item (path "bundle/…" and name alone), the image
     of a category ("bundleshop/…");
  4. Workshop: a new item, an invalid PNG rejected (nothing saved), then the icon
     sent in the creation form: its name drawn from the id and the content, its preview;
  5. these pages at 375 px (no horizontal scrolling, every button named, the palette
     included) and axe-core (WCAG 2.2 AA) without violation, picker window open included
     (scrolling list, infinite scrolling); the other pages with image fields at 320 px.
A second pass on the same stack logs in with BF_E2E_NEW_PASSWORD.

Variables: BF_E2E_HOST, BF_E2E_ADMIN_PASSWORD, BF_E2E_NEW_PASSWORD, BF_E2E_PREFIX (batch135-),
BF_E2E_OUT (/out). Exit code 0 if everything passes.
"""
import json
import os
import re
import socket
import struct
import sys
import threading
import zlib

from playwright.sync_api import sync_playwright

HOST = os.environ.get("BF_E2E_HOST", "bfserver")
ADMIN = "http://127.0.0.1:9091"
INITIAL = os.environ.get("BF_E2E_ADMIN_PASSWORD", "")
NEW_PASSWORD = os.environ.get("BF_E2E_NEW_PASSWORD", "Browser test of batch 135 images")
PREFIX = os.environ.get("BF_E2E_PREFIX", "batch135-")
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
    culprits = []
    if width > 1:
        # The deepest elements that stick out on the right (outside the scrolling regions).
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
    """Each visible button has an accessible name (text, aria-label or title)."""
    names = page.evaluate("""() => [...document.querySelectorAll('button, [role=button]')]
        .filter(b => b.offsetParent !== null || getComputedStyle(b).position === 'fixed')
        .filter(b => !(b.getAttribute('aria-label') || b.textContent.trim() || b.title))
        .map(b => b.outerHTML.slice(0, 120))""")
    check(not names, f"{label}: button(s) without a name: {names}")


def png(w, h, rgb):
    """A plain w × h PNG (without an image library)."""
    raw = b"".join(b"\x00" + bytes(rgb) * w for _ in range(h))

    def chunk(kind, data):
        return struct.pack(">I", len(data)) + kind + data + struct.pack(">I", zlib.crc32(kind + data) & 0xFFFFFFFF)

    return (b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 2, 0, 0, 0)) +
            chunk(b"IDAT", zlib.compress(raw)) + chunk(b"IEND", b""))


def part(page, selector, name):
    """The screenshot of a part of the page."""
    path = os.path.join(OUT, f"{PREFIX}{name}.png")
    page.locator(selector).first.screenshot(path=path)
    report["pages"].append({"capture": os.path.basename(path), "url": page.url})
    print("capture", os.path.basename(path), flush=True)


def dialog_layout(page, label):
    """The picker window: the list scrolls, the footer stays in the window; the
    infinite scrolling loads the next page."""
    lay = page.evaluate("""() => {
        const d = document.querySelector('dialog.pick-dialog[open]'), l = d.querySelector('.pick-grid'), f = d.querySelector('.pick-foot');
        return {scroll: l.scrollHeight > l.clientHeight + 1, foot: f.getBoundingClientRect().bottom <= d.getBoundingClientRect().bottom + 1,
                footH: f.getBoundingClientRect().height, cards: l.querySelectorAll('.pick-card').length};
    }""")
    check(lay["scroll"] and lay["foot"] and lay["footH"] > 10, f"{label}: scrolling list, footer visible {lay}")
    page.evaluate("() => { const l = document.querySelector('dialog.pick-dialog[open] .pick-grid'); l.scrollTop = l.scrollHeight; }")
    try:
        page.wait_for_function("n => document.querySelectorAll('dialog.pick-dialog[open] .pick-card').length > n", arg=lay["cards"], timeout=8000)
        more = page.locator("dialog.pick-dialog[open] .pick-card").count()
    except Exception:  # noqa: BLE001
        more = lay["cards"]
    check(more > lay["cards"], f"{label}: infinite scrolling ({lay['cards']} → {more})")


def submit(page, selector):
    with page.expect_navigation():
        page.click(selector)


def pick_button(page, field):
    """The picker button the script puts next to field #field."""
    return page.locator(f"#{field}").locator("xpath=..").locator(".pick-btn")


def choose_image(page, field, query, expect_value, label, keep_open_for_axe=False):
    """Opens the field's picker, searches for query, chooses the first image with the keyboard."""
    btn = pick_button(page, field)
    if not check(btn.count() == 1, f"{label}: picker button"):
        return
    name = btn.inner_text().strip()
    check(name.startswith("Pick an image from the list"), f"{label}: name of the button {name!r}")
    btn.click()
    dlg = page.locator("dialog.pick-dialog[open]")
    dlg.wait_for(timeout=5000)
    check("pick-images" in (dlg.get_attribute("class") or ""), f"{label}: images window")
    page.wait_for_selector("dialog.pick-dialog[open] .pick-card", timeout=8000)
    title = page.inner_text("#pick-title")
    check(title.startswith("Pick an image from content/"), f"{label}: title {title!r}")
    browse = page.locator("dialog.pick-dialog[open] .pick-card").count()
    check(browse > 0, f"{label}: browsing without typing anything ({browse})")
    page.fill("#pick-q", query)
    page.wait_for_function("q => document.querySelector('#pick-status').textContent.includes('result') && "
                           "document.querySelector('.pick-card .pick-name') && "
                           "[...document.querySelectorAll('.pick-card .pick-name')].every(n => n.textContent.toLowerCase().includes(q))",
                           arg=query.lower().split()[0], timeout=8000)
    if keep_open_for_axe:
        gap = page.evaluate("""() => { const d = document.querySelector('dialog.pick-dialog[open]');
            return d.getBoundingClientRect().bottom - d.querySelector('.pick-foot').getBoundingClientRect().bottom; }""")
        check(0 <= gap <= 4, f"{label}: footer of the window at the bottom ({gap} px above the edge)")
        shot(page, f"{label}-window-1280", full=False)
        axe(page, f"{label}-window")
    # With the keyboard: the first found is active; → then ← come back to it; Enter chooses it.
    page.keyboard.press("ArrowRight")
    page.keyboard.press("ArrowLeft")
    page.keyboard.press("Enter")
    page.wait_for_selector("dialog.pick-dialog[open]", state="detached", timeout=5000)
    value = page.input_value(f"#{field}")
    check(value == expect_value, f"{label}: value {value!r}, expected {expect_value!r}")
    chip = page.locator(f"#{field}").locator("xpath=../following-sibling::p[contains(@class,'pick-chip')][1]")
    try:
        chip.locator("img").wait_for(timeout=5000)
        loaded = chip.locator("img").evaluate("img => img.complete ? img.naturalWidth : new Promise(r => img.onload = () => r(img.naturalWidth))")
    except Exception as e:  # noqa: BLE001
        loaded = 0
        note(f"{label}: preview {e}")
    check("pick-chip-img" in (chip.get_attribute("class") or "") and loaded > 2, f"{label}: preview of the image ({loaded} px)")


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
            # A second pass on the same stack: the password is already changed.
            note("account already logged in once: password changed")
            page.goto(ADMIN + "/login")
            page.fill("#login", "admin")
            page.fill("#password", NEW_PASSWORD)
            submit(page, "button[type=submit]")
            check("/login" not in page.url, "login")

        # 2. Gates: the button of a new gate; a missing name.
        page.goto(ADMIN + "/gates/new")
        submit(page, ".gt-models a")
        new_gate = page.url.removeprefix(ADMIN)
        page.eval_on_selector("#button", "el => { el.closest('details').open = true; }")
        check(page.locator("input[data-pick^='images:gacha']").count() == 4, "new gate: image fields wired")
        choose_image(page, "button", "multi summons btn1", "gacha_multi_summons_btn1.png", "gate-button", keep_open_for_axe=True)
        page.fill("#background", "absent_du_jeu.png")
        page.wait_for_selector("#background ~ .pick-chip-err, .pick-group:has(#background) + .pick-chip-err", timeout=5000)
        warn = page.locator(".pick-group:has(#background) + .pick-chip-err").inner_text()
        check("is not an image of content/gacha/" in warn, f"gate: warning {warn!r}")
        part(page, "details:has(#background)", "gate-visuals-1280")
        page.fill("#background", "")
        shot(page, "gate-new-1280")
        axe(page, "gate-new")
        unnamed_buttons(page, "portail-nouveau 1280")
        # The two images of the tile are on the step "when".
        page.fill("#name", "Image fields gate")
        submit(page, "#gate-form .btn-gold[value='to:units']")
        submit(page, ".btn-gold[value='to:when']")
        check(page.locator("input[data-pick^='images:gacha']").count() == 2, "new gate, its tile: image fields wired")

        # 3. Shop: item (image "bundle/…", icon alone), category ("bundleshop/…").
        page.goto(ADMIN + "/shop/new")
        page.eval_on_selector("#image", "el => { el.closest('details').open = true; }")
        choose_image(page, "image", "chest thum target", "bundle/chest_thum_target.png", "offer-image")
        choose_image(page, "icon", "chest", "chest_thum.png", "offer-icon")
        part(page, ".sh-expert .gc-pair:has(#icon)", "shop-images-1280")
        shot(page, "shop-offer-1280")
        axe(page, "shop-offer")
        page.goto(ADMIN + "/shop/categories")
        if page.locator("#image").count():
            choose_image(page, "image", "EvoMat", "bundleshop/banner_EvoMat.png", "category-image")
            shot(page, "shop-category-1280")
            axe(page, "shop-category")
        else:
            check(False, "shop: category form missing")

        # 4. Workshop: a new item; an invalid PNG rejected, then the icon sent.
        page.goto(ADMIN + "/workshop/new?kind=item")
        form = page.locator("form[enctype='multipart/form-data']")
        check(form.count() == 1, "workshop: multipart form")
        hint = page.inner_text("#f-icon-help")
        check("Three ways" in hint and "Publish" in hint, f"workshop: explanation {hint!r}")
        check(page.locator("#f-icon[data-pick='images:item'][data-pick-workshop='0']").count() == 1, "workshop: picker of the icon")
        ident = page.input_value("#f-id")
        objects = lambda: re.search(r"In progress \((\d+)\)", page.content()).group(1)  # noqa: E731
        page.goto(ADMIN + "/workshop")
        before = objects()
        page.goto(ADMIN + "/workshop/new?kind=item")
        page.set_input_files("#f-icon_file", files=[{"name": "faux.png", "mimeType": "image/png", "buffer": b"not an image"}])
        # The form's own button: "Start from this template" sits inside it but belongs to the
        # form template-choice (attribute form), since batch UN1.
        submit(page, "form[enctype='multipart/form-data'] button[type=submit]:not([form])")
        content = page.text_content("body")
        check("Icon sent rejected" in content and "Attach the icon again" in content, "workshop: invalid PNG rejected")
        check(page.locator("#f-icon_file[aria-invalid=true]").count() == 1, "workshop: file field in error")
        shot(page, "workshop-rejected-1280")
        axe(page, "workshop-rejected")
        page.goto(ADMIN + "/workshop")
        check(objects() == before, f"workshop: nothing saved after the rejection ({before} → {objects()})")
        page.goto(ADMIN + "/workshop/new?kind=item")
        page.fill("#f-name", "Item of batch 135")
        page.set_input_files("#f-icon_file", files=[{"name": "icone.png", "mimeType": "image/png", "buffer": png(98, 98, (200, 60, 30))}])
        submit(page, "form[enctype='multipart/form-data'] button[type=submit]:not([form])")
        check("done=created-icon" in page.url, f"workshop: creation with the icon ({page.url})")
        icon = page.input_value("#f-icon")
        check(re.fullmatch(rf"item_thum_{ident}_[0-9a-f]{{8}}\.png", icon) is not None, f"workshop: name drawn from the id and the content {icon!r}")
        draft = re.search(r"/workshop/(\d+)", page.url).group(1)
        check(page.locator(f"#f-icon[data-pick-workshop='{draft}']").count() == 1, "workshop: picker of the content open")
        chip = page.locator(".at-icon-row .pick-chip-img")
        try:
            chip.wait_for(timeout=8000)
            text = chip.inner_text()
            loaded = chip.locator("img").evaluate("img => img.complete ? img.naturalWidth : new Promise(r => img.onload = () => r(img.naturalWidth))")
        except Exception as e:  # noqa: BLE001
            text, loaded = f"(missing: {e})", 0
        check(icon in text and "waiting for" in text and loaded == 98, f"workshop: preview of the icon sent {text!r} ({loaded} px)")
        check(f"content/item/{icon}" in page.content(), "workshop: file in \"Files\"")
        part(page, ".field:has(#f-icon)", "workshop-icon-1280")
        shot(page, "workshop-item-1280")
        axe(page, "workshop-item")
        unnamed_buttons(page, "atelier-objet 1280")
        # The workshop's picker also offers the icon sent (pending).
        pick_button(page, "f-icon").click()
        page.wait_for_selector("dialog.pick-dialog[open] .pick-card", timeout=8000)
        page.fill("#pick-q", icon.split("_")[3])
        page.wait_for_timeout(800)
        found = page.locator("dialog.pick-dialog[open] .pick-card .pick-name").all_inner_texts()
        check(icon in found, f"workshop: the pending icon in the picker ({found})")
        page.keyboard.press("Escape")

        # 5. Phone (375 px): no horizontal scrolling, every button named.
        state = ctx.storage_state()
        small = context(375, 812, True, state)
        p = small.new_page()
        for path, name in [(new_gate, "gate-new"), ("/shop/new", "shop-offer"),
                           (f"/workshop/{draft}", "workshop-item"), ("/search", "search")]:
            p.goto(ADMIN + path)
            p.wait_for_timeout(600)
            no_horizontal_scroll(p, f"{name} 375")
            unnamed_buttons(p, f"{name} 375")
            check(p.get_by_role("button", name="What do you want to do?").count() == 1, f"{name} 375: palette button named")
            shot(p, f"{name}-375")
            axe(p, f"{name}-375")
        # The other pages with image fields, at 320 px (WCAG 1.4.10).
        p.set_viewport_size({"width": 320, "height": 640})
        for path, name in [("/rotation/pool", "rotation"), ("/gates/tiles", "tiles"), ("/gates/tickets?id=1", "tickets"),
                           ("/links", "links"), ("/login-calendar/campaign", "campaign"), ("/shop/categories", "categories"),
                           (new_gate, "gate-new"), (f"/workshop/{draft}", "workshop-item"), ("/search", "search")]:
            p.goto(ADMIN + path)
            p.wait_for_timeout(700)
            check(p.locator("input[data-pick^='images:']").count() > 0 or name == "search", f"{name} 320: image field wired")
            no_horizontal_scroll(p, f"{name} 320")
            if name in ("rotation", "campaign"):
                shot(p, f"{name}-320")
        p.set_viewport_size({"width": 375, "height": 812})
        p.goto(ADMIN + f"/workshop/{draft}")
        p.wait_for_timeout(600)
        part(p, ".field:has(#f-icon)", "workshop-icon-375")
        pick_button(p, "f-icon").click()
        p.wait_for_selector("dialog.pick-dialog[open] .pick-card", timeout=8000)
        no_horizontal_scroll(p, "picker window 375")
        dialog_layout(p, "picker window 375")
        shot(p, "workshop-window-375", full=False)
        axe(p, "workshop-window-375")
        small.close()
        browser.close()

    with open(os.path.join(OUT, f"{PREFIX}report.json"), "w") as f:
        json.dump(report, f, ensure_ascii=False, indent=1)
    print(f"{len(failures)} failure(s)", flush=True)
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
