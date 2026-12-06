"""Browser test: import of the bundle of original raids through the admin (extension X8,
docs/public-sources.md, "Importer le lot des raids"). Fresh stack, empty overlay.

    BF_E2E_SCRIPT=docker/e2e/batch_raids.py BF_E2E_PREFIX=raids- \\
    BF_E2E_FILES="docker/e2e/w3.py data/game/layers/raids-origin-2026-11-12/batch-1-ai.json \\
        data/game/layers/raids-origin-2026-11-12/batch-2-raids.json" \\
    BF_E2E_ADMIN_PASSWORD='…' scripts/web-e2e.sh bf-raids_default

Flow (admin in English): login; the "Raids" page without a file (the battles of the code); the
raids before their AIs (rejection expected, nothing written); the AIs and the controlled restart
(BF_WEB_RESTART=true); the raids, pending, then a second restart; the state of the file and the
"Raids" page. The batch is looked up under its names since 2026-12-06, then under those of the
batch of 2026-11-12 (data/game/couches/raids-origine-2026-11-12/lot-1-ia.json, lot-2-raids.json),
which BF_E2E_FILES then names.
"""
import json
import os
import re
import sys
import time

sys.path.insert(0, "/e2e/docker/e2e")
import w3  # noqa: E402 : relay, wait for the game, confirmation, screenshots

from playwright.sync_api import sync_playwright  # noqa: E402

ADMIN = w3.ADMIN
# The batch directory and its two files: new names first, then those of a batch written before 2026-12-06.
BATCH, AI_FILE, RAIDS_FILE = next((b for b in (
    ("/e2e/data/game/layers/raids-origin-2026-11-12", "batch-1-ai.json", "batch-2-raids.json"),
    ("/e2e/data/game/couches/raids-origine-2026-11-12", "lot-1-ia.json", "lot-2-raids.json"))
    if os.path.isfile(os.path.join(b[0], b[1]))),
    ("/e2e/data/game/couches/raids-origine-2026-11-12", "lot-1-ia.json", "lot-2-raids.json"))


def text(page):
    return re.sub(r"\s+", " ", page.inner_text("main") if page.query_selector("main") else page.inner_text("body"))


def import_envelope(page, name, apply=True):
    """Uploads an envelope; returns (text of the preview, applied)."""
    page.goto(ADMIN + "/import")
    page.set_input_files("#file", os.path.join(BATCH, name))
    with page.expect_navigation():
        page.click("form[action='/import'] button[type=submit]")
    t = text(page)
    button = page.query_selector("form[action$='/apply'] button[type=submit]")
    print("%s: apply button: %s" % (name, "yes" if button and button.is_enabled() else "no"), flush=True)
    if not apply:
        return t, False
    if not w3.check(bool(button) and button.is_enabled(), "%s: the preview does not offer to apply: %s" % (name, t[:600])):
        return t, False
    button.click()
    w3.confirm(page)
    page.wait_for_url(lambda u: "done=import" in u, wait_until="domcontentloaded")
    return t, w3.check("Import applied" in page.content(), "%s: applied" % name)


def restart(page, wanted):
    page.goto(ADMIN + "/restart")
    w3.check(wanted in page.content(), "restart: %s pending" % wanted)
    page.click("form[action='/restart'] button[type=submit]")
    w3.confirm(page)
    page.wait_for_selector("text=Restart requested", timeout=15000)
    w3.check(w3.wait_game(False, 30), "restart: the server stopped")
    w3.check(w3.wait_game(True, 120), "restart: the server came back")
    time.sleep(2)


def raids(page, screenshot):
    """The "Raids" page of Challenges, classes unfolded; returns its text."""
    page.goto(ADMIN + "/challenges/raids")
    page.evaluate("document.querySelectorAll('details').forEach(d => { d.open = true })")
    w3.shot(page, screenshot)
    w3.no_horizontal_scroll(page, "Raids page (%s)" % screenshot)
    # The banner of the original raids and the top of the first class, at a readable size.
    page.locator("#raids-origin").scroll_into_view_if_needed()
    w3.shot(page, screenshot + "-bandeau", full=False)
    return text(page)


def main():
    w3.relay(9091, w3.HOST, 9091)
    bundle = json.load(open(os.path.join(BATCH, RAIDS_FILE), encoding="utf-8"))["files"]["server/raids.json"]
    quests = bundle.get("quests") or []
    groups = sum(len(q.get("route") or []) for q in quests)
    bosses = sum(len(q.get("bosses") or []) for q in quests)
    drops = len(bundle.get("drops") or [])
    with sync_playwright() as pw:
        browser = pw.chromium.launch()
        page = browser.new_context(viewport={"width": 1280, "height": 900}, locale="fr-FR").new_page()
        page.goto(ADMIN + "/login")
        page.fill("#login", "admin")
        page.fill("#password", w3.INITIAL)
        page.click("button[type=submit]")
        page.wait_for_url("**/password")
        page.fill("#new", w3.NEW_PASSWORD)
        page.fill("#confirm", w3.NEW_PASSWORD)
        page.click("form[action='/password'] button[type=submit]")
        page.wait_for_url("**/?ok=password")

        # 0. Without a file: the page says that everything comes from the code.
        t = raids(page, "challenges-raids-no-file")
        w3.check("No server/raids.json file" in t and "original capture" not in t and "route: code values" in t,
                 "without a file: the Raids page must tell the code values, read: %s" % t[-500:])

        # 1. The raids before their AIs: the startup would reject them, nothing must be written.
        t, _ = import_envelope(page, RAIDS_FILE, apply=False)
        rejections = re.findall(r"[^.]*would not start[^.]*\.?", t)
        w3.check("would not start: dry run: ais" in t, "raids before the AIs: a rejection is expected, read: %s" % t[:500])
        print("raids before the AIs: %s" % (rejections[0].strip()[:220] if rejections else t[:300]), flush=True)
        page.goto(ADMIN + "/overlay/file/server/raids.json")
        w3.check("Applied at startup" not in page.content() and "pending restart" not in page.content(),
                 "raids before the AIs: nothing must be written")

        # 2. The AIs, then the controlled restart.
        import_envelope(page, AI_FILE)
        restart(page, "ai.json")
        page.goto(ADMIN + "/overlay/file/server/archive/ai.json")
        w3.check("pending restart" not in page.content(), "after the restart: ai.json applied")

        # 3. The raids: validated against the AIs in service, written, waiting for the startup.
        t, _ = import_envelope(page, RAIDS_FILE)
        print("raids: preview: %s" % (re.findall(r"[^.]*raid quests?[^.]*", t) or [t[:200]])[0].strip()[:220], flush=True)
        page.goto(ADMIN + "/overlay/file/server/raids.json")
        before = text(page)
        w3.check("pending restart" in before, "raids imported: the file must wait for the restart, read: %s" % before[:400])
        w3.shot(page, "overlay-raids-pending")
        restart(page, "raids.json")

        # 4. Taken at startup: the state of the file, then the "Raids" page.
        page.goto(ADMIN + "/overlay/file/server/raids.json")
        state = text(page)
        wanted = "Applied at startup: %d raid quest(s) (%d route group(s), %d bosses), drops of %d bosses." % (
            len(quests), groups, bosses, drops)
        w3.check(wanted in state, "state of the file: expected \"%s\", read: %s" % (wanted, state[:500]))
        print("state of the file: %s" % (re.findall(r"Applied at startup[^.]*\.", state) or ["(absent)"])[0], flush=True)
        w3.shot(page, "overlay-raids-applied")
        t = raids(page, "challenges-raids-origin")
        w3.check("Original raids served" in t and "%d quest(s)" % len(quests) in t and "original drops for %d boss(es)" % drops in t,
                 "Raids page: the banner of the original raids, read: %s" % t[-700:])
        n_route = len(re.findall(r"route: original capture", t))
        n_boss = len(re.findall(r"bosses: original capture", t))
        w3.check(n_route == len(quests), "Raids page: %d mission(s) with an original route, %d quests in the bundle" % (n_route, len(quests)))
        w3.check(n_boss == sum(1 for q in quests if q.get("bosses")),
                 "Raids page: %d mission(s) with original bosses, %d in the bundle" % (n_boss, sum(1 for q in quests if q.get("bosses"))))
        print("Raids page: %d mission(s) with an original route, %d with original bosses, %d mention(s) of \"original drops\"" % (
            n_route, n_boss, len(re.findall(r"original drops \(", t))), flush=True)
        browser.close()
    print("%d failure(s)" % len(w3.failures), flush=True)
    return 1 if w3.failures else 0


if __name__ == "__main__":
    sys.exit(main())
