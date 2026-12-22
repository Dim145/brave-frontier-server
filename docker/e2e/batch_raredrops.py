"""Browser test: import of the "raredrops" bundle through the admin (docs/public-sources.md,
"La page Reddit raredrops"), on a separate stack whose database and overlay are copies of those
of bf-dev (original raids already served, drops of 98 bosses).

    BF_E2E_SCRIPT=docker/e2e/batch_raredrops.py BF_E2E_PREFIX=raredrops- \\
    BF_E2E_FILES="docker/e2e/w3.py data/game/layers/raids-raredrops-2026-11-22/batch-raredrops.json" \\
    BF_E2E_ADMIN_PASSWORD='<temporary password from bfserver admin-reset-password admin>' \\
    scripts/web-e2e.sh bf-raredrops_default

Flow (admin in English): login with the temporary password, forced change; the "Raids" page
before (drops of 98 bosses); the preview of the import (accepted, one file changed:
server/raids.json); applying, the controlled restart (BF_WEB_RESTART=true); the state of the file
and the "Raids" page after (drops of 110 bosses).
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
# The bundle under its name since 2026-12-06, else under that of the batch of 2026-11-22
# (data/game/couches/raids-raredrops-2026-11-22/lot-raredrops.json, which BF_E2E_FILES then names).
BUNDLE = next((p for p in ("/e2e/data/game/layers/raids-raredrops-2026-11-22/batch-raredrops.json",
                           "/e2e/data/game/couches/raids-raredrops-2026-11-22/lot-raredrops.json") if os.path.isfile(p)),
              "/e2e/data/game/couches/raids-raredrops-2026-11-22/lot-raredrops.json")


def text(page):
    return re.sub(r"\s+", " ", page.inner_text("main") if page.query_selector("main") else page.inner_text("body"))


def raids(page, screenshot):
    page.goto(ADMIN + "/challenges/raids")
    w3.shot(page, screenshot, full=False)
    w3.no_horizontal_scroll(page, "Raids page (%s)" % screenshot)
    return text(page)


def main():
    w3.relay(9091, w3.HOST, 9091)
    bundle = json.load(open(BUNDLE, encoding="utf-8"))["files"]["server/raids.json"]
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

        # 0. Before: the original raids of bf-dev, drops of 98 bosses.
        t = raids(page, "challenges-raids-before")
        w3.check("original drops for 98 boss(es)" in t, "before: drops of 98 bosses expected, read: %s" % t[:600])

        # 1. The preview: accepted, server/raids.json alone.
        page.goto(ADMIN + "/import")
        page.set_input_files("#file", BUNDLE)
        with page.expect_navigation():
            page.click("form[action='/import'] button[type=submit]")
        preview = text(page)
        w3.shot(page, "import-preview")
        button = page.query_selector("form[action$='/apply'] button[type=submit]")
        w3.check(bool(button) and button.is_enabled(), "preview: the import must be applicable, read: %s" % preview[:800])
        w3.check("server/raids.json" in preview and "rejected" not in preview.lower(), "preview: %s" % preview[:800])
        print("preview: %s" % preview[:400], flush=True)

        # 2. Apply (the password may be asked again: sensitive mode), then restart.
        button.click()
        w3.confirm(page)
        page.wait_for_load_state("domcontentloaded")
        time.sleep(1)
        if "/reauth" in page.url:
            print("password asked again (sensitive mode)", flush=True)
            w3.shot(page, "reauth", full=False)
            page.fill("input[type=password]", w3.NEW_PASSWORD)
            with page.expect_navigation():
                page.click("form[action='/reauth'] button[type=submit]")
            time.sleep(1)
            kept = page.query_selector("button[name=op][value=send]")
            button = page.query_selector("form[action$='/apply'] button[type=submit]")
            if kept:  # the form was kept: sent with one click
                kept.click()
                page.wait_for_load_state("domcontentloaded")
                time.sleep(1)
            elif button:
                button.click()
                w3.confirm(page)
                page.wait_for_load_state("domcontentloaded")
                time.sleep(1)
        if "done=import" not in page.url:
            w3.shot(page, "after-apply", full=False)
            print("after \"Apply\": %s: %s" % (page.url, text(page)[:800]), flush=True)
        w3.check("Import applied" in page.content(), "import applied (page %s)" % page.url)
        page.goto(ADMIN + "/overlay/file/server/raids.json")
        w3.check("pending restart" in text(page), "raids imported: the file must wait for the restart")
        page.goto(ADMIN + "/restart")
        w3.check("raids.json" in page.content(), "restart: raids.json pending")
        page.click("form[action='/restart'] button[type=submit]")
        w3.confirm(page)
        page.wait_for_selector("text=Restart requested", timeout=15000)
        w3.check(w3.wait_game(False, 30), "restart: the server stopped")
        w3.check(w3.wait_game(True, 120), "restart: the server came back")
        time.sleep(2)

        # 3. Taken at startup: the state of the file, then the "Raids" page.
        page.goto(ADMIN + "/overlay/file/server/raids.json")
        state = text(page)
        wanted = "Applied at startup: %d raid quest(s) (%d route group(s), %d bosses), drops of %d bosses." % (
            len(quests), groups, bosses, drops)
        w3.check(wanted in state, "state of the file: expected \"%s\", read: %s" % (wanted, state[:500]))
        print("state of the file: %s" % (re.findall(r"Applied at startup[^.]*\.", state) or ["(absent)"])[0], flush=True)
        w3.shot(page, "overlay-raids-applied", full=False)
        t = raids(page, "challenges-raids-after")
        w3.check("original drops for %d boss(es)" % drops in t, "after: drops of %d bosses expected, read: %s" % (drops, t[:600]))
        browser.close()
    print("failures: %d" % len(w3.failures), flush=True)
    for f in w3.failures:
        print(" -", f, flush=True)
    sys.exit(1 if w3.failures else 0)


if __name__ == "__main__":
    main()
