"""Browser test of batch W13 (challenges and operations), Playwright in a container.

Run by scripts/web-e2e.sh (BF_E2E_SCRIPT=docker/e2e/w13.py) in the pinned Playwright image, on
the Docker network of a fresh stack ("admin" account never logged in, empty overlay) whose
database holds the test players of the batch (T13A to T13D; see docs/web/challenges.md): a raid
room in the lobby, an abandoned one, one where a run is open, a Frontier Gate played and some
Frontier Hunter service this week. A local TCP relay shows the admin to the browser as an SSH
tunnel would (127.0.0.1:9091), as docker/e2e/w10.py does.

Flow (real test):
  1. login of the initial account, forced change;
  2. overview; raids: the three rooms and their state; the room with a run does not close
     (rejected by the server, 409); the abandoned room closes; the player engaged in the run
     cannot be fixed (409);
  3. fix of a player's class and dawn;
  4. Frontier Gate: gates, progress of the player, reset of everything;
  5. Frontier Hunter: current week, player, rank rewards (dry-run validation, write); the
     event in service (extension X7, server/frontier_hunter.json): the list, a rejection next
     to the field, dry-run validation, write, the pending banner, tablet and mobile, then back
     to the original event (the file is deleted: the overlay stays empty);
  6. Colosseum, Arena, daily tasks, tabs of the player;
  7. operations: files requested and missing on the game port, metrics;
  8. audit log: the closing, the fix, the reset and the rejections;
  9. key pages on a tablet and a phone (no horizontal scrolling, height recorded); axe-core.

Variables: BF_E2E_HOST, BF_E2E_ADMIN_PASSWORD, BF_E2E_NEW_PASSWORD, BF_E2E_PREFIX (w13-),
BF_E2E_OUT (/out). BF_E2E_ONLY=event: only the login and the Frontier Hunter event in
service, on a fresh stack without the test players (screenshots w13-fh-*). Exit code 0 if
everything passes.
"""
import json
import os
import socket
import sys
import threading
import urllib.error
import urllib.request

from playwright.sync_api import sync_playwright

HOST = os.environ.get("BF_E2E_HOST", "bfserver")
ADMIN = "http://127.0.0.1:9091"
GAME = f"http://{HOST}:8080"
INITIAL = os.environ.get("BF_E2E_ADMIN_PASSWORD", "")
NEW_PASSWORD = os.environ.get("BF_E2E_NEW_PASSWORD", "Browser test of the W13 challenges")
PREFIX = os.environ.get("BF_E2E_PREFIX", "w13-")
OUT = os.environ.get("BF_E2E_OUT", "/out")
AXE = "/vendor/axe.min.js"
ONLY = os.environ.get("BF_E2E_ONLY", "")
# Height beyond which a phone page is judged oversized.
TALL = 9000

failures = []
report = {"pages": [], "axe": {}, "failures": failures, "notes": [], "heights_375": {}}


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


def reauth(page):
    """Sensitive mode has expired: the password is asked for again, then the action replays."""
    if "/reauth" in page.url:
        page.fill("input[type=password]", NEW_PASSWORD)
        submit(page, "form[action='/reauth'] button[type=submit]")
        # The form was kept: "Here is what you were about to do", sent with one click.
        if "/reauth/resume" in page.url:
            submit(page, "button[name=op][value=send]")
        return True
    return False


def confirmed(page, selector):
    """Clicks a button with a confirmation, confirms in the dialog, waits for the next page."""
    page.click(selector)
    page.wait_for_selector("dialog[open] #confirm-ok", timeout=5000)
    with page.expect_navigation():
        page.click("dialog[open] #confirm-ok")


def forged_post(page, path, fields):
    """A sending the page does not offer, with the CSRF token of the open page: (status, body)."""
    return page.evaluate("""async ([path, fields]) => {
        const body = new URLSearchParams(fields);
        body.set('csrf', document.querySelector('input[name=csrf]').value);
        const r = await fetch(path, {method: 'POST', body, credentials: 'same-origin', redirect: 'manual'});
        return [r.status, await r.text()];
    }""", [path, fields])


def room_of(page, master):
    """The link of the room whose master has this name, in the list of rooms."""
    href = page.eval_on_selector(f"tbody tr:has-text('{master}') th a", "a => a.getAttribute('href')")
    return href


def game_get(path):
    try:
        with urllib.request.urlopen(GAME + path, timeout=10) as r:
            return r.status
    except urllib.error.HTTPError as e:
        return e.code


def hunter_event(page, ctx, context):
    """The Frontier Hunter event in service (extension X7): list, rejection, preview, write, return."""
    path = "/challenges/frontier-hunter/event"
    back = "form[aria-label=\"Back to the original event\"] button[type=submit]"
    page.goto(ADMIN + path)
    content = page.content()
    check(all(t in content for t in ("Events of challenge_mst (", "original event", "Monday just after midnight (server time)", "Validate as a dry run")),
          "event in service: the list, the original event, the warning, the form")
    check("pending restart" not in content.lower() and "pending restart" not in content and page.locator(back).count() == 0,
          "event in service: nothing pending on an empty overlay")
    served = page.inner_text("section[aria-labelledby=title-service] dl .mono")
    shot(page, "fh-event-1280")
    axe(page, "fh-event")

    # The "Pick" link of the first row of the table fills the form.
    page.goto(ADMIN + path + "?page=1")
    submit(page, "tbody tr:first-child td.actions a")
    chosen = page.input_value("#event")
    check(chosen not in ("", served), f"event in service: the Pick link offers event {chosen} (in service: {served})")

    # A rejection by the server's reader, next to the field; nothing is written.
    page.fill("#event", "999999")
    submit(page, "#choice .form-actions button[name=op][value=check]")
    check("Event 999999 is not in challenge_mst." in page.inner_text("#event-err") and
          page.get_attribute("#event", "aria-invalid") == "true", "event in service: rejection shown next to the field")
    shot(page, "fh-event-rejected-1280")
    axe(page, "fh-event-rejected")

    # Dry-run validation, then write: the file waits for the restart.
    page.fill("#event", chosen)
    submit(page, "#choice .form-actions button[name=op][value=check]")
    content = page.content()
    check("server/frontier_hunter.json" in content and "The server would take this change" in content and f"event {chosen}" in content,
          "event in service: dry-run validation")
    shot(page, "fh-event-preview-1280")
    axe(page, "fh-event-preview")
    submit(page, "#choice .form-actions button[name=op][value=save]")
    content = page.content()
    check("done=event" in page.url and "Pending restart." in content and page.locator(back).count() == 1,
          "event in service: written, pending restart")
    check(page.inner_text("section[aria-labelledby=title-service] dl .mono") == served,
          "event in service: the game still serves the previous event")
    # The "In service" panel describes what the game serves (tables loaded at startup): its
    # quests, its dungeon, and the chosen event announced for the next startup.
    panel = page.locator("section[aria-labelledby=title-service]")
    check(panel.locator("a[href^='/missions/']").count() >= 1 and "removed at the next startup" not in panel.inner_text(),
          "event in service: the quests of the served event, read in the loaded tables")
    check(f"no. {chosen}" in panel.inner_text().replace(" ", " ") and "pending restart" in panel.inner_text().lower(),
          f"event in service: event {chosen} announced for the next startup")
    shot(page, "fh-event-written-1280")
    axe(page, "fh-event-written")
    page.goto(ADMIN + "/audit-log?action=overlay.write")
    check("server/frontier_hunter.json" in page.content(), "audit log: the write of the event in service")

    # Tablet and phone, the file pending.
    state = ctx.storage_state()
    for label, (w, h, mobile) in {"768": (768, 1024, False), "375": (375, 812, True)}.items():
        small = context(w, h, mobile, state)
        p = small.new_page()
        p.goto(ADMIN + path)
        no_horizontal_scroll(p, f"fh-evenement {label}")
        shot(p, f"fh-event-{label}")
        if mobile:
            height = p.evaluate("document.documentElement.scrollHeight")
            report["heights_375"]["fh-event"] = height
            check(height <= TALL, f"fh-evenement 375: page {height} px high")
            axe(p, "fh-event-375")
        small.close()

    # Back to the original event: the file is deleted, nothing is pending any more.
    page.goto(ADMIN + path)
    confirmed(page, back)
    content = page.content()
    check("done=origin" in page.url and "The file is deleted" in content and "pending restart" not in content.lower()
          and "pending restart" not in content, "event in service: back to the original event")
    shot(page, "fh-event-origin-1280")


def finish():
    name = "fh-report" if ONLY == "event" else "report"
    with open(os.path.join(OUT, f"{PREFIX}{name}.json"), "w") as f:
        json.dump(report, f, ensure_ascii=False, indent=1)
    print(f"{len(failures)} failure(s)", flush=True)
    return 1 if failures else 0


def main():
    os.makedirs(OUT, exist_ok=True)
    relay(9091, HOST, 9091)
    with sync_playwright() as pw:
        browser = pw.chromium.launch()

        def context(width, height, mobile=False, state=None):
            return browser.new_context(viewport={"width": width, "height": height}, device_scale_factor=2 if mobile else 1,
                                       is_mobile=mobile, has_touch=mobile, bypass_csp=True, locale="en-US",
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

        if ONLY == "event":
            # Only the Frontier Hunter event in service: a fresh stack is enough.
            hunter_event(page, ctx, context)
            note("heights at 375 px: " + json.dumps(report["heights_375"], ensure_ascii=False))
            browser.close()
            return finish()

        # 2. Overview, raids.
        page.goto(ADMIN + "/challenges")
        content = page.content()
        check(all(t in content for t in ("Raids", "Frontier Gate", "Frontier Hunter", "Colosseum", "Arena", "Daily tasks")),
              "overview: one card per mode")
        check('href="/operations"' in content, "menu: Operations entry")
        shot(page, "preview-1280")
        axe(page, "preview")

        page.goto(ADMIN + "/challenges/raids")
        content = page.content()
        check(all(t in content for t in ("W13 Alice", "W13 Cara", "W13 Dan", "in the lobby", "abandoned", "on a run")),
              "raids: the three rooms and their state")
        lobby, abandoned, running = room_of(page, "W13 Alice"), room_of(page, "W13 Cara"), room_of(page, "W13 Dan")
        shot(page, "raids-1280")
        axe(page, "raids")

        # The room with a run: no form, and a forged sending is rejected without writing anything.
        page.goto(ADMIN + running)
        content = page.content()
        check("A run is open" in content and f'action="{running}/close"' not in content,
              "room with a run: no closing offered")
        shot(page, "room-course-1280")
        axe(page, "room-course")
        page.goto(ADMIN + abandoned)
        content = page.content()
        check("Close this abandoned room" in content, "abandoned room: closing offered")
        status, body = forged_post(page, running + "/close", {"reason": "W13 test: forged sending"})
        check(status == 409 and "no write to the raid tables" in body, f"room with a run: forged sending rejected ({status})")
        status, body = forged_post(page, lobby + "/close", {"reason": "W13 test: forged sending"})
        check(status == 409 and "not abandoned" in body, f"room in the lobby: forged sending rejected ({status})")
        status, body = forged_post(page, "/challenges/players/T13D/raid", {"class": "5", "dawn": "3", "reason": "W13 test: forged sending"})
        check(status == 409 and "open raid run" in body, f"player on a run: forged fix rejected ({status})")

        # The abandoned room closes.
        shot(page, "room-abandoned-1280")
        axe(page, "room-abandoned")
        page.fill("#reason", "W13 test: abandoned room")
        confirmed(page, f"form[action='{abandoned}/close'] button[type=submit]")
        if reauth(page):
            note("closing: password asked for again")
        check("done=room" in page.url and "The room is closed" in page.content(), "abandoned room: closed")
        shot(page, "room-closed-1280")
        page.goto(ADMIN + "/challenges/raids")
        check(f'href="{abandoned}"' not in page.content(), "raids: the closed room has left the list")

        # The player engaged in the run: the fix waits.
        page.goto(ADMIN + "/challenges/players/T13D/raid")
        content = page.content()
        check("The fix waits for the end of the open run" in content and 'action="/challenges/players/T13D/raid"' not in content,
              "player on a run: no fix offered")
        shot(page, "player-raid-course-1280")

        # 3. Fix of the class and the dawn.
        page.goto(ADMIN + "/challenges/players/T13A/raid")
        check(page.inner_text("label[for=class]").strip().endswith("2") and page.inner_text("label[for=dawn]").strip().endswith("1"),
              "T13A: class 2, one orb")
        shot(page, "player-raid-1280")
        axe(page, "player-raid")
        page.select_option("#class", "3")
        page.select_option("#dawn", "3")
        page.fill("#reason-raid", "W13 test: fix")
        submit(page, "form[action='/challenges/players/T13A/raid'] button[type=submit]")
        check("done=raid" in page.url and page.inner_text("label[for=class]").strip().endswith("3")
              and page.inner_text("label[for=dawn]").strip().endswith("3"), "T13A: class 3, full dawn")
        shot(page, "player-raid-fixed-1280")

        # 4. Frontier Gate.
        page.goto(ADMIN + "/challenges/frontier-gate")
        check("Gates and rewards" in page.content(), "Frontier Gate: gates")
        shot(page, "frontier-gate-1280")
        axe(page, "frontier-gate")
        page.goto(ADMIN + "/challenges/players/T13A/frontier-gate")
        content = page.content()
        check("Floors cleared" in content and "Gates (2)" in content, "T13A: two gates and a run")
        shot(page, "player-gate-1280")
        axe(page, "player-gate")
        page.check("#scope-all")
        page.fill("#reason-gate", "W13 test: reset")
        confirmed(page, "form[action='/challenges/players/T13A/frontier-gate'] button[type=submit]")
        if reauth(page):
            note("reset: password asked for again")
        content = page.content()
        check("done=gate" in page.url and "Gates (0)" in content and "No run is open" in content,
              "T13A: Frontier Gate reset")
        shot(page, "player-gate-zero-1280")

        # 5. Frontier Hunter.
        page.goto(ADMIN + "/challenges/frontier-hunter")
        content = page.content()
        check(all(t in content for t in ("W13 Alice", "W13 Bob", "W13 Cara")), "Frontier Hunter: the current week")
        text = page.inner_text("main")
        check(text.find("W13 Alice") < text.find("W13 Bob") < text.find("W13 Cara"), "Frontier Hunter: Alice, Bob, Cara in the order of service")
        shot(page, "frontier-hunter-1280")
        axe(page, "frontier-hunter")
        page.goto(ADMIN + "/challenges/players/T13A/frontier-hunter")
        check("W13 Alice" in page.content(), "T13A: Frontier Hunter")
        shot(page, "player-hunter-1280")
        axe(page, "player-hunter")
        page.goto(ADMIN + "/challenges/frontier-hunter/rewards")
        check("Add a reward" in page.content(), "rank rewards: editable")
        shot(page, "rewards-rank-1280")
        axe(page, "rewards-rank")
        submit(page, "tbody tr:first-child td.actions a")
        quantity = page.input_value("#quantity")
        page.fill("#quantity", str(int(quantity or "1") + 2))
        shot(page, "rewards-rank-line-1280")
        axe(page, "rewards-rank-line")
        submit(page, "#line .form-actions button[name=op][value=check]")
        check("challenge_rank_reward_mst.json" in page.content(), "rank rewards: dry-run validation")
        shot(page, "rewards-rank-preview-1280")
        axe(page, "rewards-rank-preview")
        submit(page, "#line .form-actions button[name=op][value=save]")
        content = page.content()
        check("done=saved" in page.url and "after the next restart" in content, "rank rewards: written, pending restart")
        shot(page, "rewards-rank-written-1280")
        hunter_event(page, ctx, context)

        # 6. Colosseum, Arena, daily tasks, tabs of the player.
        for path, name, text in [("/challenges/colosseum", "colosseum", "Colosseum"), ("/challenges/arena", "arena", "Arena"),
                                 ("/challenges/tasks", "tasks", "Daily tasks"),
                                 ("/challenges/players/T13A/colosseum", "player-colosseum", "W13 Alice"),
                                 ("/challenges/players/T13A/arena", "player-arena", "W13 Alice"),
                                 ("/challenges/players/T13A/tasks", "player-tasks", "W13 Alice")]:
            page.goto(ADMIN + path)
            check(text in page.content(), f"{name}: page")
            shot(page, f"{name}-1280")
            axe(page, name)

        # 7. Operations: missing files requested on the game port, then the two pages.
        codes = [game_get("/content/w13/absent.png") for _ in range(3)]
        codes += [game_get("/content/w13/absent.dat") for _ in range(2)]
        codes.append(game_get("/content/w13/Thumbs.db"))
        note(f"game port: responses to the missing files {codes}")
        check(codes[:3] == [200, 200, 200] and codes[3:5] == [404, 404] and codes[5] == 200, f"missing files: image replaced, 404, empty response ({codes})")
        page.goto(ADMIN + "/operations/missing-files")
        content = page.content()
        check(all(t in content for t in ("/content/w13/absent.png", "/content/w13/absent.dat", "replacement image", "empty response")),
              "missing files: the three paths and what the client received")
        text = page.inner_text("tbody")
        check(text.find("absent.png") < text.find("absent.dat") < text.find("Thumbs.db"), "missing files: the most requested first")
        shot(page, "files-missing-1280")
        axe(page, "files-missing")
        page.fill("#filter", "dat")
        submit(page, "form[action='/operations/missing-files'] button[type=submit]")
        check("1 file(s) out of 3" in page.content(), "missing files: filter")
        listing = page.evaluate("async () => { const r = await fetch('/operations/missing-files.txt'); return [r.status, await r.text()]; }")
        check(listing[0] == 200 and "3\t/content/w13/absent.png" in listing[1] and "2\t/content/w13/absent.dat" in listing[1],
              "missing files: text list")
        page.goto(ADMIN + "/operations")
        content = page.content()
        check(all(t in content for t in ("HTTP requests by route", "/content/w13/absent.png", "404 × 2", "Players in the game")),
              "metrics: routes of the game port and codes")
        shot(page, "metrics-1280")
        axe(page, "metrics")

        # 8. Audit log: the closing, the fix, the reset, the rejections.
        for action, wanted in [("challenges.raid_room.close", "member(s) out"), ("players.raid.update", "class 2 → 3"),
                               ("players.frontier_gate.reset", "gate(s) reset")]:
            page.goto(ADMIN + "/audit-log?action=" + action)
            content = page.content()
            check(action in content and wanted in content, f"audit log: {action}")
            shot(page, f"journal-{action.replace('.', '-')}-1280")
        page.goto(ADMIN + "/audit-log?action=players.raid.update\&target_id=T13D")
        check("T13D" in page.content(), "audit log: the rejection of the fix during the run")

        # 9. Tablet and phone.
        state = ctx.storage_state()
        pages = [("/challenges", "preview"), ("/challenges/raids", "raids"), (running, "room-course"), ("/challenges/players/T13A/raid", "player-raid"),
                 ("/challenges/frontier-gate", "frontier-gate"), ("/challenges/players/T13A/frontier-gate", "player-gate"),
                 ("/challenges/frontier-hunter", "frontier-hunter"), ("/challenges/players/T13A/frontier-hunter", "player-hunter"),
                 ("/challenges/frontier-hunter/rewards", "rewards-rank"), ("/challenges/colosseum", "colosseum"), ("/challenges/arena", "arena"),
                 ("/challenges/tasks", "tasks"), ("/challenges/players/T13A/tasks", "player-tasks"), ("/operations", "metrics"),
                 ("/operations/missing-files", "files-missing")]
        for label, (w, h, mobile) in {"768": (768, 1024, False), "375": (375, 812, True)}.items():
            small = context(w, h, mobile, state)
            p = small.new_page()
            for path, name in pages:
                p.goto(ADMIN + path)
                no_horizontal_scroll(p, f"{name} {label}")
                shot(p, f"{name}-{label}")
                if mobile:
                    height = p.evaluate("document.documentElement.scrollHeight")
                    report["heights_375"][name] = height
                    check(height <= TALL, f"{name} 375: page {height} px high")
            if mobile:
                for path, name in [("/challenges/raids", "raids-375"), ("/challenges/players/T13A/raid", "player-raid-375"),
                                   ("/challenges/frontier-hunter/rewards", "rewards-rank-375"), ("/operations", "metrics-375"),
                                   ("/operations/missing-files", "files-missing-375")]:
                    p.goto(ADMIN + path)
                    axe(p, name)
            small.close()
        note("heights at 375 px: " + json.dumps(report["heights_375"], ensure_ascii=False))
        browser.close()
    return finish()


if __name__ == "__main__":
    sys.exit(main())
