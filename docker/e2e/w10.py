"""Browser test of batch W10 (gifts and bonuses), Playwright in a container.

Started by scripts/web-e2e.sh (BF_E2E_SCRIPT=docker/e2e/w10.py) in the pinned Playwright
image, on the Docker network of a fresh stack ("admin" account never logged in, empty
overlay) where three test players exist in the database (T10A, T10B, T10C; see
docs/web/gifts.md). A local TCP relay presents the admin to the browser as an SSH tunnel
would (127.0.0.1:9091), as in docker/e2e/w8.py.

Flow (real test, admin in English):
  1. login of the initial account, forced change;
  2. campaigns: empty list, "Outage compensation" template, target narrowed to two listed
     players, "Count the players" (preview), draft;
  3. sending: the campaign finishes, the gift is in a player's box (sheet of batch W4);
     cancellation: the unclaimed gifts leave the boxes;
  4. campaign scheduled for the coming minute: the server's scheduler launches it by itself;
  5. settings: tuning.json validated as a dry run then written (live), capture, starter
     pack, bosses;
  6. key pages on tablet and mobile (no horizontal scrolling); axe-core.

Variables: BF_E2E_HOST, BF_E2E_ADMIN_PASSWORD, BF_E2E_NEW_PASSWORD, BF_E2E_PREFIX (w10-),
BF_E2E_OUT (/out). Exit code 0 if everything passes.
"""
import datetime
import json
import os
import socket
import sys
import threading
import time

from playwright.sync_api import sync_playwright

HOST = os.environ.get("BF_E2E_HOST", "bfserver")
ADMIN = "http://127.0.0.1:9091"
INITIAL = os.environ.get("BF_E2E_ADMIN_PASSWORD", "")
NEW_PASSWORD = os.environ.get("BF_E2E_NEW_PASSWORD", "Browser test of the W10 gifts")
PREFIX = os.environ.get("BF_E2E_PREFIX", "w10-")
OUT = os.environ.get("BF_E2E_OUT", "/out")
AXE = "/vendor/axe.min.js"
GIFT_TEXT = "Sorry for the downtime! Thank you for your patience."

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


# The buttons of the journey "Give a gift": the visible "Continue" of a step, and the one that sends.
CONTINUE = ".gc-bar button[name=op][value=save]"
SEND = "button[form=gc-send]"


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


def confirm(page):
    page.wait_for_selector("dialog[open] #confirm-ok", timeout=5000)
    page.click("dialog[open] #confirm-ok")


def submit(page, selector):
    with page.expect_navigation():
        page.click(selector)



def confirmed(page, selector):
    """Clicks a button with confirmation, confirms in the dialog, waits for the next page."""
    page.click(selector)
    page.wait_for_selector("dialog[open] #confirm-ok", timeout=5000)
    with page.expect_navigation():
        page.click("dialog[open] #confirm-ok")


def wait_state(page, url, wanted, unwanted=(), timeout=30):
    """Reloads the page until it reads wanted there (and none of the unwanted texts any more)."""
    end = time.time() + timeout
    while True:
        page.goto(url)
        content = page.content()
        if wanted in content and not any(u in content for u in unwanted):
            return True
        if time.time() > end:
            return False
        time.sleep(1)


def main():
    os.makedirs(OUT, exist_ok=True)
    relay(9091, HOST, 9091)
    with sync_playwright() as pw:
        browser = pw.chromium.launch()

        def context(width, height, mobile=False, state=None):
            return browser.new_context(viewport={"width": width, "height": height}, device_scale_factor=2 if mobile else 1,
                                       is_mobile=mobile, has_touch=mobile, bypass_csp=True, locale="fr-FR",
                                       timezone_id="Europe/Paris", storage_state=state)

        # 1. Login, forced change.
        ctx = context(1280, 900)
        page = ctx.new_page()
        page.goto(ADMIN + "/login")
        page.fill("#login", "admin")
        page.fill("#password", INITIAL)
        page.click("button[type=submit]")
        page.wait_for_url("**/password")
        page.fill("#new", NEW_PASSWORD)
        page.fill("#confirm", NEW_PASSWORD)
        page.click("form[action='/password'] button[type=submit]")
        page.wait_for_url("**/?ok=password")

        # 2. Campaigns: empty list, then the four steps from a model.
        page.goto(ADMIN + "/gifts")
        content = page.content()
        check("No campaigns" in content, "empty list")
        check("template=outage" in content, "the models")
        check("does not run in this process" not in content, "the scheduler runs in the server")
        shot(page, "gifts-1280")
        axe(page, "gifts")
        page.goto(ADMIN + "/gifts/new?template=outage")
        check(page.input_value("#lot0_n") == "3" and page.input_value("#description") == GIFT_TEXT, "model: gifts and text filled in")
        shot(page, "template-1280")
        axe(page, "step what")
        page.fill("#title", "W10 test: compensation")
        submit(page, CONTINUE)
        check(page.url.endswith("/who"), f"draft saved at the first step: {page.url}")
        base = page.url.removesuffix("/who")
        campaign = base
        page.check("#aud-list")
        page.fill("#ids", "T10A\nT10B\nunknown")
        page.wait_for_selector("#gc-unknown:has-text('unknown')", timeout=5000)
        check("2 players" in page.inner_text("#gc-read"), "audience: 2 players counted, the unknown id named")
        shot(page, "who-1280")
        axe(page, "step who")
        submit(page, CONTINUE)
        check(page.url.endswith("/when"), "step when")
        page.check("#rhythm-now")
        shot(page, "when-1280")
        axe(page, "step when")
        submit(page, CONTINUE)
        content = page.content()
        check(page.url.endswith("/check") and "Read this before you confirm" in content and "They will be left out: unknown." in content,
              "check: the sentence and the unknown id")
        shot(page, "check-1280")
        axe(page, "step check")
        page.goto(ADMIN + "/players/T10A/gifts")
        check(GIFT_TEXT not in page.content(), "nothing goes out before the last step")
        page.goto(campaign)
        check("Nothing has gone out." in page.content(), "the draft waits, with its Resume button")
        shot(page, "draft-1280")
        axe(page, "draft")

        # 3. Sending, a player's Presents box, cancellation.
        page.goto(base + "/check")
        submit(page, SEND)
        check(page.url.endswith("/next") and "And now?" in page.content(), "campaign launched, then: and now?")
        shot(page, "next-1280")
        axe(page, "and now")
        check(wait_state(page, campaign, "2 of 2 players received it.", ("Sending in progress",)), "campaign done")
        content = page.content()
        check("2 / 2" in content and "Put in the boxes" in content, "progress: 2 players served out of 2")
        shot(page, "ended-1280")
        axe(page, "ended")
        page.goto(ADMIN + "/players/T10A/gifts")
        check(GIFT_TEXT in page.content(), "the gift is in the box of T10A")
        shot(page, "box-player-1280")
        page.goto(ADMIN + "/players/T10C/gifts")
        check(GIFT_TEXT not in page.content(), "T10C, outside the list, received nothing")
        page.goto(campaign)
        confirmed(page, "form[action$='/cancel'] button[type=submit]")
        check("done=cancelled" in page.url, "campaign cancelled")
        check(wait_state(page, campaign, "The gifts not claimed yet left the Presents boxes.", ("Withdrawal in progress",)), "withdrawal done")
        shot(page, "cancelled-1280")
        axe(page, "cancelled")
        page.goto(ADMIN + "/players/T10A/gifts")
        check(GIFT_TEXT not in page.content(), "the unclaimed gift left the box of T10A")

        # 4. Campaign scheduled for the coming minute: the server launches it by itself.
        start = datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(seconds=45)
        start = start.replace(second=0, microsecond=0) + datetime.timedelta(minutes=1)
        page.goto(ADMIN + "/gifts/new?template=event")
        page.fill("#title", "W10 test: scheduled")
        page.fill("#description", "Scheduled gift W10")
        submit(page, CONTINUE)
        scheduled = page.url.removesuffix("/who")
        page.check("#aud-all")
        submit(page, CONTINUE)
        page.check("#rhythm-once")
        page.fill("#day", start.strftime("%Y-%m-%d"))
        page.fill("#time", start.strftime("%H:%M"))
        submit(page, CONTINUE)
        submit(page, SEND)
        check(page.url.endswith("/next") and "Your gift is scheduled" in page.content(), "campaign scheduled")
        shot(page, "scheduled-1280")
        axe(page, "scheduled")
        note(f"campaign scheduled for {start.isoformat()}")

        # 5. Settings: tuning.json validated as a dry run then written; the other editors.
        page.goto(ADMIN + "/gifts/settings")
        check("hot-reloaded" in page.content(), "settings: hot-reloaded")
        shot(page, "settings-1280")
        axe(page, "settings")
        page.fill("#capture_floor_pct", "45")
        page.fill("#fusion_sp_chance_pct", "150")
        # The browser already bounds the input (max=100): with its validation off, the server refuses.
        page.eval_on_selector("form[action='/gifts/settings']", "f => { f.noValidate = true; }")
        submit(page, ".savebar-actions button[name=op][value=save]")
        check("a number from 0 to 100." in page.content(), "settings: bound rejected, tied to the field")
        shot(page, "settings-error-1280")
        page.fill("#fusion_sp_chance_pct", "25")
        submit(page, ".savebar-actions button[name=op][value=check]")
        content = page.content()
        check("as soon as it is written, without a restart" in content and "server/tuning.json" in content, "settings: dry-run validation")
        shot(page, "settings-preview-1280")
        axe(page, "settings-preview")
        submit(page, ".savebar-actions button[name=op][value=save]")
        check("done=saved" in page.url and page.input_value("#capture_floor_pct") == "45", "settings written")
        check(page.locator("form:has(input[name=op][value=undo])").count() == 1, "settings: the receipt offers the undo")
        shot(page, "settings-written-1280")
        for path, name, text in [("/gifts/capture", "capture", "New rule"), ("/gifts/starter", "starter", "Starter pack"),
                                 ("/gifts/boss", "boss", "read at startup")]:
            page.goto(ADMIN + path)
            check(text in page.content(), f"{name}: page")
            shot(page, f"{name}-1280")
            axe(page, name)
        page.goto(ADMIN + "/gifts/boss")
        page.fill("#chance1", "30")
        submit(page, ".savebar-actions button[name=op][value=save]")
        check("done=saved" in page.url and "Pending restart." in page.content(), "boss: written, pending restart")
        shot(page, "boss-written-1280")

        # 6. Tablet and mobile.
        state = ctx.storage_state()
        for label, (w, h, mobile) in {"768": (768, 1024, False), "375": (375, 812, True)}.items():
            small = context(w, h, mobile, state)
            p = small.new_page()
            for path, name in [("/gifts", "gifts"), ("/gifts/new?template=outage", "template"), (campaign.replace(ADMIN, ""), "cancelled"),
                               ("/gifts/settings", "settings"), ("/gifts/capture", "capture"), ("/gifts/starter", "starter"),
                               ("/gifts/boss", "boss")]:
                p.goto(ADMIN + path)
                no_horizontal_scroll(p, f"{name} {label}")
                shot(p, f"{name}-{label}")
            if mobile:
                axe(p, "boss-375")
            small.close()

        # 4 (continued). The scheduler launched the scheduled campaign at its time.
        wait = max(0, (start - datetime.datetime.now(datetime.timezone.utc)).total_seconds()) + 45
        check(wait_state(page, scheduled, "3 of 3 players received it.", ("Sending in progress",), timeout=wait), "scheduled campaign: launched and done by the server")
        check("3 / 3" in page.content(), "scheduled campaign: 3 players served")
        shot(page, "scheduled-ended-1280")
        page.goto(ADMIN + "/audit-log?target_kind=campaign&action=gifts.campaign.start")
        # The actor name of the server's own entries is "server" (admincore.SystemActor).
        check("<strong>server</strong>" in page.content(), "log: start in the name of the server")
        shot(page, "journal-1280")
        page.goto(ADMIN + "/players/T10C/gifts")
        check("Scheduled gift W10" in page.content(), "the scheduled gift is in the box of T10C")
        browser.close()

    with open(os.path.join(OUT, f"{PREFIX}report.json"), "w") as f:
        json.dump(report, f, ensure_ascii=False, indent=1)
    print(f"{len(failures)} failure(s)", flush=True)
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
