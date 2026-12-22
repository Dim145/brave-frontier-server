"""Browser test of batch W3 (balance overlay), Playwright in a container.

Started by scripts/web-e2e.sh (BF_E2E_SCRIPT=docker/e2e/w3.py) in the pinned Playwright
image, on the Docker network of a fresh stack ("admin" account never logged in, empty
overlay) started with BF_WEB_RESTART=true. As in docker/e2e/run.py, a local TCP relay
presents the admin to the browser as an SSH tunnel would (127.0.0.1:9091); it survives the
restart of the server.

Flow (admin in English):
  1. login of the initial account, forced change; the empty overlay;
  2. JSON editor: new server/tuning.json checked (preview, differences) then saved; an
     out-of-bounds value rejected without a write; a second version;
  3. a file read at startup (server/archive/boss_drops.json): pending restart on its record
     page, the list and the dashboard;
  4. versions, back to the first version of tuning.json (confirmation);
  5. import of an envelope (preview file by file, apply, confirmation); full export
     (envelope read back);
  6. controlled restart (confirmation), the server comes back, boss_drops.json applied;
  7. key pages on tablet and mobile (no horizontal scrolling); axe-core.

Variables: BF_E2E_HOST, BF_E2E_ADMIN_PASSWORD, BF_E2E_NEW_PASSWORD, BF_E2E_PREFIX (w3-),
BF_E2E_OUT (/out). Exit code 0 if everything passes.
"""
import json
import os
import socket
import sys
import threading
import time
import urllib.request

from playwright.sync_api import sync_playwright

HOST = os.environ.get("BF_E2E_HOST", "bfserver")
GAME = f"http://{HOST}:8080"
ADMIN = "http://127.0.0.1:9091"
INITIAL = os.environ.get("BF_E2E_ADMIN_PASSWORD", "")
NEW_PASSWORD = os.environ.get("BF_E2E_NEW_PASSWORD", "Browser test of the W3 overlay")
PREFIX = os.environ.get("BF_E2E_PREFIX", "w3-")
OUT = os.environ.get("BF_E2E_OUT", "/out")
AXE = "/vendor/axe.min.js"

failures = []
report = {"pages": [], "axe": {}, "failures": failures, "notes": []}


def relay(local_port, target_host, target_port):
    """TCP relay 127.0.0.1:local_port -> target; a refused connection (server restarting)
    only closes the browser's."""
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
    """The <dialog> confirmation of the admin's script."""
    page.wait_for_selector("dialog[open] #confirm-ok", timeout=5000)
    page.click("dialog[open] #confirm-ok")


def editor_submit(page, op):
    with page.expect_navigation():
        page.click(f"button[name=op][value={op}]")


def wait_game(up, timeout=90):
    """Waits until the game port answers (up) or no longer answers (not up)."""
    end = time.time() + timeout
    while time.time() < end:
        try:
            with urllib.request.urlopen(GAME + "/healthz", timeout=2) as r:
                ok = r.status == 200
        except Exception:
            ok = False
        if ok == up:
            return True
        time.sleep(0.5)
    return False


TUNING_1 = '{\n  "fusion_sp_chance_pct": 25,\n  "capture_floor_pct": 35\n}\n'
TUNING_2 = '{\n  "fusion_sp_chance_pct": 40,\n  "capture_floor_pct": 35\n}\n'
TUNING_BAD = '{\n  "fusion_sp_chance_pct": 300\n}\n'
BOSS = '{\n  "chance_by_line_rarity": [0, 30, 30, 30, 30, 15, 8, 4, 2],\n  "drop_merit_percent": 40\n}\n'
ENVELOPE = {
    "format": "bf-web-export", "version": 1, "exported_at": "2026-11-09T12:00:00Z", "server_commit": "e2e",
    "domain": "bonus",
    "files": {
        "server/tuning.json": {"fusion_sp_chance_pct": 30, "capture_floor_pct": 35},
        "server/capture.json": {"units": {"10011": {"rate": 5}}},
    },
    "records": {},
}


def main():
    os.makedirs(OUT, exist_ok=True)
    relay(9091, HOST, 9091)
    with sync_playwright() as pw:
        browser = pw.chromium.launch()

        def context(width, height, mobile=False, state=None):
            # bypass_csp: only to inject axe-core; the pages keep their CSP.
            return browser.new_context(viewport={"width": width, "height": height}, device_scale_factor=2 if mobile else 1,
                                       is_mobile=mobile, has_touch=mobile, bypass_csp=True, locale="fr-FR",
                                       timezone_id="Europe/Paris", storage_state=state)

        # 1. Login, forced change, empty overlay.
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
        page.goto(ADMIN + "/overlay")
        content = page.content()
        check("server/rules.json" in content and "Files present" in content, "empty overlay: fixed files")
        shot(page, "overlay-empty-1280")
        axe(page, "overlay-list")

        # 2. Editor: new file checked, then saved.
        page.goto(ADMIN + "/overlay/edit?path=server/tuning.json")
        page.fill("#json-content", TUNING_1)
        editor_submit(page, "check")
        content = page.content()
        check("The server would take this file" in content, "editor: check accepted")
        check("Applied live" in content, "editor: \"live\" effect")
        shot(page, "editor-check-1280")
        axe(page, "editor-check")
        editor_submit(page, "save")
        check("/overlay/file/server/tuning.json?done=saved" in page.url, f"editor: saved ({page.url})")
        check("File saved." in page.content(), "record page: message")
        check("applied" in page.content(), "record page: applied")
        shot(page, "file-1280")
        axe(page, "file")

        # Rejection: nothing is written.
        page.goto(ADMIN + "/overlay/edit/server/tuning.json")
        page.fill("#json-content", TUNING_BAD)
        editor_submit(page, "save")
        content = page.content()
        check("Rejected by the dry-run validation" in content and "fusion_sp_chance_pct must be from 0 to 100" in content,
              "editor: rejection shown")
        shot(page, "editor-rejected-1280")
        page.goto(ADMIN + "/overlay/edit/server/tuning.json")
        check("capture_floor_pct" in page.input_value("#json-content") and "300" not in page.input_value("#json-content"),
              "editor: content unchanged after the rejection")
        page.fill("#json-content", TUNING_2)
        editor_submit(page, "save")
        check("done=saved" in page.url, "editor: second version")

        # 3. File read at startup: pending.
        page.goto(ADMIN + "/overlay/edit?path=server/archive/boss_drops.json")
        page.fill("#json-content", BOSS)
        editor_submit(page, "check")
        check("Applied at the next startup" in page.content(), "editor: \"at the next startup\" effect")
        editor_submit(page, "save")
        check("pending restart" in page.content(), "record page: pending restart")
        shot(page, "file-en-waiting-1280")
        page.goto(ADMIN + "/overlay")
        check("Pending restart" in page.content(), "list: pending panel")
        shot(page, "overlay-1280")
        page.goto(ADMIN + "/")
        check("1 pending restart" in page.content() and "pending restart" in page.content(), "dashboard: pending")
        shot(page, "dashboard-1280")

        # 4. Versions and back to the first version of tuning.json.
        page.goto(ADMIN + "/overlay/versions")
        rows = page.locator(".gl-history .gl-item").count()
        check(rows >= 3, f"versions: {rows} row(s)")
        shot(page, "versions-1280")
        axe(page, "versions")
        page.goto(ADMIN + "/overlay/file/server/tuning.json")
        links = page.locator(".gl-history a[href^='/overlay/versions/']")
        first = links.nth(links.count() - 1).get_attribute("href")
        page.goto(ADMIN + first)
        check(page.locator("form[action$='/restore']").count() == 1 and "Go back to this version" in page.content(), "version: restore form")
        shot(page, "version-1280")
        axe(page, "version")
        page.click("form[action$='/restore'] button[type=submit]")
        confirm(page)
        page.wait_for_url(lambda u: "done=reverted" in u, wait_until="domcontentloaded")
        check("Version restored." in page.content(), "restore: message")
        page.goto(ADMIN + "/overlay/edit/server/tuning.json")
        check('"fusion_sp_chance_pct": 25' in page.input_value("#json-content"), "restore: content of the first version")

        # 5. Import of an envelope, then full export.
        page.goto(ADMIN + "/import")
        shot(page, "import-1280")
        axe(page, "import")
        page.set_input_files("#file", files=[{"name": "overlay-bonus.json", "mimeType": "application/json",
                                                  "buffer": json.dumps(ENVELOPE).encode()}])
        with page.expect_navigation():
            page.click("form[action='/import'] button[type=submit]")
        content = page.content()
        check("/import/" in page.url and "Apply the import" in content and "server/capture.json" in content,
              f"import: preview ({page.url})")
        shot(page, "import-preview-1280")
        axe(page, "import-preview")
        preview_url = page.url
        page.click("form[action$='/apply'] button[type=submit]")
        confirm(page)
        page.wait_for_url(lambda u: "done=import" in u, wait_until="domcontentloaded")
        check("Import applied" in page.content(), "import: applied")
        page.goto(preview_url)
        check("expired" in page.content() or "already applied" in page.content(), "import: single-use token")
        page.goto(ADMIN + "/export")
        shot(page, "export-1280")
        axe(page, "export")
        data = page.evaluate("""async () => {
            const r = await fetch('/export/download?all=1');
            return {status: r.status, disp: r.headers.get('content-disposition'), body: await r.json()};
        }""")
        check(data["status"] == 200 and data["disp"].startswith("attachment") and data["body"]["format"] == "bf-web-export"
              and "server/archive/boss_drops.json" in data["body"]["files"], f"export: {data['status']} {data['disp']}")
        note(f"full export: {len(data['body']['files'])} file(s)")

        # 7 (before the restart). Tablet and mobile.
        state = ctx.storage_state()
        for width, height, mobile, label in ((768, 1024, False, "768"), (375, 812, True, "375")):
            small = context(width, height, mobile, state)
            p = small.new_page()
            for path, name in (("/overlay", "overlay"), ("/overlay/file/server/tuning.json", "file"),
                               ("/overlay/versions", "versions"), ("/import", "import"), ("/restart", "restart")):
                p.goto(ADMIN + path)
                no_horizontal_scroll(p, f"{name} {label}")
                shot(p, f"{name}-{label}")
            p.goto(ADMIN + "/overlay/edit/server/tuning.json")
            p.fill("#json-content", TUNING_2)
            with p.expect_navigation():
                p.click("button[name=op][value=check]")
            no_horizontal_scroll(p, f"editor checked {label}")
            shot(p, f"editor-check-{label}")
            small.close()

        # 6. Controlled restart: the server comes back, boss_drops.json is applied.
        page.goto(ADMIN + "/restart")
        check("boss_drops.json" in page.content() and "1 change waits" in page.content(), "restart: pending change listed")
        shot(page, "restart-1280")
        axe(page, "restart")
        page.click("form[action='/restart'] button[type=submit]")
        confirm(page)
        page.wait_for_selector("text=Restart requested", timeout=15000)
        check("Restart requested" in page.content(), "restart: requested")
        shot(page, "restart-requested-1280")
        went_down = wait_game(False, 30)
        check(went_down, "restart: the server stopped")
        came_back = wait_game(True, 120)
        check(came_back, "restart: the server came back")
        time.sleep(2)
        page.goto(ADMIN + "/overlay/file/server/archive/boss_drops.json")
        content = page.content()
        check("pending restart" not in content and "Applied at startup." in content,
              "after the restart: boss_drops.json applied")
        shot(page, "after-restart-1280")
        page.goto(ADMIN + "/")
        content = page.content()
        check("pending restart" not in content and "pending restart" not in content,
              "after the restart: nothing pending on the dashboard any more")
        browser.close()

    with open(os.path.join(OUT, f"{PREFIX}report.json"), "w") as f:
        json.dump(report, f, ensure_ascii=False, indent=1)
    print(f"{len(failures)} failure(s)", flush=True)
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
