"""Browser test: import of the batch of original battles through the admin
(docs/public-sources.md, "Importer le lot"). Fresh stack, empty overlay.

    BF_E2E_SCRIPT=docker/e2e/batch_fights.py \\
    BF_E2E_FILES="docker/e2e/w3.py data/game/layers/fights-origin-2026-11-12/batch-1-ai.json \\
        data/game/layers/fights-origin-2026-11-12/batch-2-fights.json \\
        data/game/layers/fights-origin-2026-11-12/batch-3-fights-to-check.json" \\
    BF_E2E_ADMIN_PASSWORD='…' scripts/web-e2e.sh bf-donnees_default

Flow (admin in English): login; the battles before their AIs (rejection expected, nothing
written); the AIs; controlled restart (BF_WEB_RESTART=true); the two batches of battles;
state of the files. The batch is looked up under its names since 2026-12-06, then under those of the
batch of 2026-11-12 (data/game/couches/combats-origine-2026-11-12/lot-1-ia.json, lot-2-combats.json,
lot-3-combats-a-verifier.json), which BF_E2E_FILES then names.
"""
import json
import os
import re
import sys
import time

sys.path.insert(0, "/e2e/docker/e2e")
import w3  # noqa: E402 : relay, wait for the game, confirmation

from playwright.sync_api import sync_playwright  # noqa: E402

ADMIN = w3.ADMIN
# The batch directory and its three files: new names first, then those of a batch written before 2026-12-06.
BATCH, AI_FILE, FIGHTS_FILE, CHECK_FILE = next((b for b in (
    ("/e2e/data/game/layers/fights-origin-2026-11-12", "batch-1-ai.json", "batch-2-fights.json", "batch-3-fights-to-check.json"),
    ("/e2e/data/game/couches/combats-origine-2026-11-12", "lot-1-ia.json", "lot-2-combats.json", "lot-3-combats-a-verifier.json"))
    if os.path.isfile(os.path.join(b[0], b[1]))),
    ("/e2e/data/game/couches/combats-origine-2026-11-12", "lot-1-ia.json", "lot-2-combats.json", "lot-3-combats-a-verifier.json"))


def text(page):
    return re.sub(r"\s+", " ", page.inner_text("main") if page.query_selector("main") else page.inner_text("body"))


def import_envelope(page, name, apply=True):
    """Uploads an envelope; returns (preview text, applied)."""
    page.goto(ADMIN + "/import")
    page.set_input_files("#file", os.path.join(BATCH, name))
    with page.expect_navigation():
        page.click("form[action='/import'] button[type=submit]")
    t = text(page)
    button = page.query_selector("form[action$='/apply'] button[type=submit]")
    print("%s: preview %s; apply button: %s" % (name, page.url.split("/import")[-1][:12] or "(none)",
                                                "yes" if button and button.is_enabled() else "no"), flush=True)
    if not apply:
        return t, False
    if not w3.check(bool(button) and button.is_enabled(), "%s: the preview does not offer to apply: %s" % (name, t[:600])):
        return t, False
    button.click()
    w3.confirm(page)
    page.wait_for_url(lambda u: "done=import" in u, wait_until="domcontentloaded")
    return t, w3.check("Import applied" in page.content(), "%s: applied" % name)


def main():
    w3.relay(9091, w3.HOST, 9091)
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

        # 1. The battles before their AIs: the loader would reject them, nothing must be written.
        t, _ = import_envelope(page, FIGHTS_FILE, apply=False)
        rejections = re.findall(r"[^.]*(?:AI archive record|dry run)[^.]*\.", t)
        w3.check("dry run" in t or "AI" in t, "battles before the AIs: a rejection is expected, read: %s" % t[:400])
        print("battles before the AIs: %s" % (rejections[0].strip()[:200] if rejections else t[:300]), flush=True)

        # 2. The AIs, then the controlled restart.
        import_envelope(page, AI_FILE)
        page.goto(ADMIN + "/restart")
        w3.check("ai.json" in page.content(), "restart: ai.json pending")
        page.click("form[action='/restart'] button[type=submit]")
        w3.confirm(page)
        page.wait_for_selector("text=Restart requested", timeout=15000)
        w3.check(w3.wait_game(False, 30), "restart: the server stopped")
        w3.check(w3.wait_game(True, 120), "restart: the server came back")
        time.sleep(2)
        page.goto(ADMIN + "/overlay/file/server/archive/ai.json")
        w3.check("pending restart" not in page.content(), "after the restart: ai.json applied")

        # 3. The battles.
        import_envelope(page, FIGHTS_FILE)
        import_envelope(page, CHECK_FILE)
        time.sleep(3)
        page.goto(ADMIN + "/missions/battles")
        t = text(page)
        expected = [int(k.rsplit("/", 1)[1][:-5]) for f in (FIGHTS_FILE, CHECK_FILE)
                    for k in json.load(open(os.path.join(BATCH, f), encoding="utf-8"))["files"]]
        seen = [m for m in expected if re.search(r"\b%d\b" % m, t)]
        w3.check(len(seen) == len(expected), "hand-made battles listed: %d out of %d" % (len(seen), len(expected)))
        print("hand-made battles listed: %d out of %d; \"rejected\" on the page: %s" % (
            len(seen), len(expected), "yes" if "rejected" in t else "no"), flush=True)
        browser.close()
    print("%d failure(s)" % len(w3.failures), flush=True)
    return 1 if w3.failures else 0


if __name__ == "__main__":
    sys.exit(main())
