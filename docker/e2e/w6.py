"""Browser test of batch W6 (missions, rules, Vortex, calendar), Playwright in a container.

Run by scripts/web-e2e.sh (BF_E2E_SCRIPT=docker/e2e/w6.py) in the pinned Playwright
image, on the Docker network of a fresh stack ("admin" account never logged in, empty
overlay). A local TCP relay presents the admin to the browser as an SSH tunnel
(127.0.0.1:9091), like docker/e2e/w3.py.

Flow (real test):
  1. login with the initial account, forced change;
  2. tree of the missions: lands, a zone, an open mission;
  3. rules: a window the forge rejects is not written (message of the forge); a
     window closed on the mission is validated as a dry run then written; the game port
     (forgeStatus.php) shows it reloaded, the delay is measured, the mission reads "closed";
     the window reopened, the mission is "open" again, delay measured;
  4. condition and squad forms, date simulator, Vortex, calendar and
     "see the game at …";
  5. handmade battles: the archive's battle exported as a template, a file the
     loader rejects (nothing written), dry-run validation, write, live reload measured
     on the mission's page, export, removal;
  6. rewards of a mission: forge rejection, dry-run validation, write, "pending
     restart"; Vortex days (server/vortex.json): rejection, dry-run validation,
     write of a dungeon and of the weekend effect, "pending restart";
  7. open points: link from the page of a gate, story prerequisites, fallbacks;
  8. key pages on tablet and mobile (no horizontal scrolling, height of the long pages
     measured); axe-core.

Second pass, after a restart of the server (the account already has its password): the
rewards and the Vortex days written in the first pass are applied (pages, game's
report); then they are removed (empty overlay).

Variables: BF_E2E_HOST, BF_E2E_ADMIN_PASSWORD, BF_E2E_NEW_PASSWORD, BF_E2E_PREFIX (w6-),
BF_E2E_OUT (/out). Exit code 0 if everything passes.
"""
import json
import os
import re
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
NEW_PASSWORD = os.environ.get("BF_E2E_NEW_PASSWORD", "Browser test of the W6 missions")
PREFIX = os.environ.get("BF_E2E_PREFIX", "w6-")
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


def shown(page):
    """The text of the page (not its HTML: apostrophes and quotes unescaped; not its rendering:
    no CSS text-transform)."""
    return page.text_content("body")


def wait_game(up, timeout=90):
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


def game_json(path):
    with urllib.request.urlopen(GAME + path, timeout=10) as r:
        return json.loads(r.read().decode("utf-8"))


WINDOW = "w6-test"


def rules_status():
    return game_json("/bf/gme/forgeStatus.php")["rules"]


def wait_rules(page, pred, timeout=8.0):
    """Waits until the game port shows the wanted rules; returns the delay in seconds.

    An admin page is requested at each round: like a game request, it makes the
    server reload rules.json if it changed (at most every 2 s)."""
    start = time.time()
    while time.time() - start < timeout:
        page.request.get(ADMIN + "/missions/rules")
        st = rules_status()
        if pred(st):
            return time.time() - start, st
        time.sleep(0.1)
    return None, rules_status()


FIGHT_NAME = "W6 hand-built fight"


def mission_candidates(page):
    """The missions of the zone shown that a player can reach (open or under a prerequisite)."""
    return page.evaluate("""() => [...document.querySelectorAll('.ms-dungeon .ms-rows > li')]
        .filter(li => /\\bopen\\b|under a prerequisite/.test(li.querySelector('.ms-state').textContent))
        .map(li => li.querySelector('a.ms-name')).filter(a => a).map(a => a.getAttribute('href'))""")


def fights(page, candidates):
    """Handmade battles: template from the archive, rejection, dry-run validation, write, live
    reload, export, removal."""
    page.goto(ADMIN + "/missions/battles")
    check("No handmade battle" in shown(page), "battles: empty list")
    shot(page, "combats-empty-1280")
    # A mission whose archive battle passes the loader as it is.
    chosen, record = None, None
    for href in candidates[:12]:
        mid = href.rsplit("/", 1)[1]
        r = page.request.get(ADMIN + f"/missions/battles/export?mission={mid}&source=archive")
        if r.status != 200:
            continue
        rec = json.loads(r.text())
        rec["name"] = FIGHT_NAME
        page.goto(ADMIN + f"/missions/battles?mission={mid}")
        page.fill("#battle-text", json.dumps(rec, ensure_ascii=False, indent=1))
        submit(page, "form#upload button.btn-blue[name=op][value=check]")
        if "The server would take this change" in shown(page):
            chosen, record = mid, rec
            break
        note(f"archive battle of mission {mid} rejected as it is by the loader, next mission")
    if not check(chosen is not None, "battles: no mission whose archive battle uploads"):
        return
    check("replaces the archive's" in shown(page) and "Applied live" in shown(page), "battle: effects of the preview")
    shot(page, "combat-preview-1280")
    axe(page, "battle, preview")
    # A file the loader rejects: nothing is written.
    page.fill("#battle-text", json.dumps({"id": int(chosen)}))
    submit(page, "form#upload button[name=op][value=save]")
    content = shown(page)
    check("Nothing was written" in content and "does not parse" in content, "battle rejected: message of the loader")
    shot(page, "combat-rejected-1280")
    page.goto(ADMIN + "/missions/battles")
    check("No handmade battle" in shown(page), "battle rejected: nothing is written")
    # Write: check (the form records the fingerprint), then write.
    page.goto(ADMIN + f"/missions/battles?mission={chosen}")
    page.fill("#battle-text", json.dumps(record, ensure_ascii=False, indent=1))
    submit(page, "form#upload button.btn-blue[name=op][value=check]")
    t0 = time.time()
    submit(page, "form#upload button[name=op][value=save]")
    check("done=battle" in page.url, f"battle: write ({page.url})")
    served = None
    while time.time() - t0 < 8:
        page.goto(ADMIN + f"/missions/{chosen}")
        if "handmade battle" in page.text_content("#state-mission"):
            served = time.time() - t0
            break
        time.sleep(0.2)
    check(served is not None, "battle: served by the game in less than 8 s")
    if served is not None:
        note(f"handmade battle of mission {chosen}: served by the game {served:.2f} s after the click (mission page)")
    check("Served at MissionStart" in shown(page) and "Battle served (handmade)" in shown(page), "mission page: handmade battle served")
    shot(page, "mission-combat-1280")
    axe(page, "mission, handmade battle")
    page.goto(ADMIN + "/missions/battles")
    check("Battles in place (1)" in shown(page), "battles: one battle in place")
    shot(page, "combats-1280")
    axe(page, "battles")
    r = page.request.get(ADMIN + f"/missions/battles/export?mission={chosen}")
    check(r.status == 200 and json.loads(r.text()).get("name") == FIGHT_NAME, "battle: export of the handmade file")
    # Removal from the mission's page.
    page.goto(ADMIN + f"/missions/{chosen}")
    page.click("form[action='/missions/battles/remove'] button[type=submit]")
    with page.expect_navigation():
        confirm(page)
    check("done=battle-removed" in page.url, f"battle: removal ({page.url})")
    gone = None
    t0 = time.time()
    while time.time() - t0 < 8:
        page.goto(ADMIN + f"/missions/{chosen}")
        if "handmade battle" not in page.text_content("#state-mission"):
            gone = time.time() - t0
            break
        time.sleep(0.2)
    check(gone is not None, "battle removed: the archive is served again")
    check("The game serves the archive's battle." in shown(page), "mission page: archive battle after the removal")


def rewards(page, mission_id):
    """Rewards: forge rejection, dry-run validation, write, pending restart."""
    url = ADMIN + f"/missions/rewards/{mission_id}"
    page.goto(url)
    check("What the game pays now" in shown(page), "rewards: page")
    # The raw field is left before the click (blur): its "change" redraws the reward editor
    # above the buttons, which moves them down while a click is under way and loses it.
    page.fill("#reward-first", "99:1:1:0:0")
    page.locator("#reward-first").blur()
    submit(page, "button[name=op][value=save]")
    content = shown(page)
    check("Nothing was written" in content and "the present box cannot pay reward type 99" in content, "rewards: forge rejection")
    shot(page, "rewards-rejected-1280")
    check("mission_mst.json" not in game_json("/bf/gme/forgeStatus.php").get("mst", {}), "rewards: nothing in the game's report")
    page.fill("#reward-first", "8:0:1:0:0")
    page.fill("#reward-repeated", "daily:3,3:0:5000:0:0")
    page.locator("#reward-repeated").blur()
    submit(page, "button.btn-blue[name=op][value=check]")
    content = shown(page)
    check("The server would take this change" in content and "Applied at the next startup" in content and "1 × gems" in content,
          "rewards: dry-run validation")
    shot(page, "rewards-preview-1280")
    axe(page, "rewards, preview")
    submit(page, "button[name=op][value=save]")
    check("done=rewards" in page.url, f"rewards: write ({page.url})")
    content = shown(page)
    check("pending restart" in content and "At the next startup" in content, "rewards: pending restart")
    shot(page, "rewards-1280")
    axe(page, "rewards")
    page.goto(ADMIN + f"/missions/{mission_id}")
    check("pending restart" in page.inner_text("#rewards-pending"), "mission page: rewards pending")
    return mission_id


def vortex(page):
    """Vortex days: rejection, dry-run validation, write of a dungeon and of the weekend."""
    page.goto(ADMIN + "/missions/vortex?day=all")
    edit = page.get_attribute("#table-matrix a[href^='/missions/vortex/edit?dungeon=']", "href")
    if not check(bool(edit), "Vortex: a dungeon of the rotation to edit"):
        return "/missions/vortex/edit"
    page.goto(ADMIN + edit)
    page.check("input[name=mode][value=days]")
    for token in ("mon", "tue", "wed", "thu", "fri", "sat", "sun"):
        page.uncheck(f"input[name=days][value={token}]")
    submit(page, "button[name=op][value=save]")
    check("Tick at least one day" in shown(page), "Vortex: no day ticked, rejection")
    page.check("input[name=mode][value=days]")
    page.check("input[name=days][value=tue]")
    page.check("input[name=days][value=thu]")
    submit(page, "button.btn-blue[name=op][value=check]")
    content = shown(page)
    check("The server would take this change" in content and "→ Tue Thu" in content and "Applied at the next startup" in content,
          "Vortex: dry-run validation")
    shot(page, "vortex-modifier-1280")
    axe(page, "vortex, edit")
    submit(page, "button[name=op][value=save]")
    check("done=vortex" in page.url, f"Vortex: write ({page.url})")
    page.goto(ADMIN + "/missions/vortex/edit")
    page.check("input[name=mode][value=yes]")
    submit(page, "button[name=op][value=save]")
    check("done=vortex" in page.url, f"Vortex: weekend effect ({page.url})")
    page.goto(ADMIN + "/missions/vortex?day=all")
    content = shown(page)
    check("pending restart" in content and "asked: Tue Thu" in content and "weekend effect: yes" in content,
          "Vortex: requests pending restart")
    check("no file" in page.inner_text("#vortex-startup"), "Vortex: nothing is applied before the restart")
    shot(page, "vortex-waiting-1280")
    axe(page, "vortex, pending")
    return edit


def open_points(page, zone):
    """Link from a gate, fallbacks of a zone."""
    page.goto(ADMIN + "/gates")
    portal = page.evaluate(r"""() => { const a = [...document.querySelectorAll('a[href^="/gates/"]')]
        .find(a => /^\/gates\/\d+$/.test(a.getAttribute('href'))); return a ? a.getAttribute('href') : null; }""")
    if check(bool(portal), "gates: a gate page"):
        gate = portal.rsplit("/", 1)[1]
        page.goto(ADMIN + portal)
        link = page.get_attribute(f"a[href='/missions/rules/window?gate={gate}']", "href")
        check(bool(link), "gate: link to a window on this gate")
        shot(page, "gate-link-1280")
        if link:
            page.goto(ADMIN + link)
            check(page.input_value("#rule-gates") == gate, "window: the gate is offered as a target")
    page.goto(ADMIN + zone + "&expand=1")
    check("Fold the missions" in shown(page) or page.locator("details[open]").count() > 0, "zone: missions unfolded")


def after_restart(page, context):
    """Second pass: what the first one wrote is applied after the restart, then removed."""
    page.goto(ADMIN + "/missions/vortex?day=all")
    boot = page.inner_text("#vortex-startup")
    check("applied" in boot and "1 dungeon(s) on chosen days" in boot, f"after restart: vortex.json applied ({boot!r})")
    content = shown(page)
    check("days from vortex.json" in content, "after restart: the matrix follows vortex.json")
    check("active" in page.inner_text("#vortex-weekend"), "after restart: weekend effect active")
    row = page.evaluate("""() => { const tr = [...document.querySelectorAll('#table-matrix tbody tr')]
        .find(tr => tr.textContent.includes('days from vortex.json'));
        return tr ? [...tr.querySelectorAll('td')].slice(0, 7).map(td => td.classList.contains('on')) : null; }""")
    check(row == [False, True, False, True, False, True, True], f"after restart: Tuesday, Thursday and the weekend ({row})")
    shot(page, "vortex-applique-1280")
    axe(page, "vortex, applied")
    status = game_json("/bf/gme/forgeStatus.php")
    mst = status.get("mst", {}).get("mission_mst.json", {})
    check(mst.get("applied") is True, f"after restart: mission_mst.json in the game's report ({mst})")
    # The mission of the first pass: the first of the first zone of land 1.
    page.goto(ADMIN + "/missions?land=1")
    page.goto(ADMIN + page.get_attribute("#zones .ms-card a", "href"))
    candidates = mission_candidates(page)
    if check(bool(candidates), "after restart: the mission of the first pass"):
        mid = candidates[0].rsplit("/", 1)[1]
        page.goto(ADMIN + f"/missions/rewards/{mid}")
        check("1 × gems" in page.inner_text("#served-first"), "after restart: the reward is served")
        check(page.locator("#pending-rewards").count() == 0, "after restart: nothing pending any more")
        shot(page, "rewards-applied-1280")
        # Back to the image.
        page.click("form[data-confirm] button[type=submit]")
        with page.expect_navigation():
            confirm(page)
        check("done=rewards" in page.url or "done=unchanged" in page.url, f"rewards given back to the image ({page.url})")
    # The Vortex requests removed: the empty file is deleted.
    page.goto(ADMIN + "/missions/vortex?day=all")
    first = page.get_attribute("#table-matrix a[href^='/missions/vortex/edit?dungeon=']", "href")
    # The two wide forms, on the phone.
    c2 = context(375, 812, True, page.context.storage_state())
    p2 = c2.new_page()
    for name, path in (("combats", "/missions/battles?mission=1"), ("vortex-modifier", first or "/missions/vortex/edit"),
                       ("vortex-week-end", "/missions/vortex/edit")):
        p2.goto(ADMIN + path)
        no_horizontal_scroll(p2, f"{name} at 375 px")
        shot(p2, f"{name}-375")
    p2.goto(ADMIN + "/missions/vortex/edit")
    axe(p2, "vortex, weekend (mobile)")
    c2.close()
    edit = page.evaluate("""() => { const tr = [...document.querySelectorAll('#table-matrix tbody tr')]
        .find(tr => tr.textContent.includes('asked: ')); const a = tr && tr.querySelector('a[href^="/missions/vortex/edit"]');
        return a ? a.getAttribute('href') : null; }""")
    if check(bool(edit), "after restart: the requested dungeon"):
        page.goto(ADMIN + edit)
        page.check("input[name=mode][value=image]")
        submit(page, "button[name=op][value=save]")
    page.goto(ADMIN + "/missions/vortex/edit")
    page.check("input[name=mode][value=config]")
    submit(page, "button[name=op][value=save]")
    page.goto(ADMIN + "/missions/vortex?day=all")
    check("no dungeon" in page.inner_text("#vortex-requests"), "Vortex: no request written any more")
    note("second pass: rewards and Vortex days applied after restart, then removed")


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
        submit(page, "button[type=submit]")
        if "/login" in page.url:
            # Second pass: the account already has its password, the server restarted.
            page.fill("#login", "admin")
            page.fill("#password", NEW_PASSWORD)
            submit(page, "button[type=submit]")
            check("/login" not in page.url, "second pass: login")
            after_restart(page, context)
            browser.close()
            return finish("report-restart")
        page.wait_for_url("**/password")
        page.fill("#new", NEW_PASSWORD)
        page.fill("#confirm", NEW_PASSWORD)
        page.click("form[action='/password'] button[type=submit]")
        page.wait_for_url("**/?ok=password")

        # 2. Tree: lands, first zone of land 1, an open mission.
        page.goto(ADMIN + "/missions")
        content = shown(page)
        check("Lands (" in content and "Vortex and special modes" in content, "tree: lands")
        shot(page, "tree-1280")
        axe(page, "tree")
        page.goto(ADMIN + "/missions?land=1")
        zone = page.get_attribute("#zones .ms-card a", "href")
        check(bool(zone), "land 1: a zone")
        page.goto(ADMIN + zone)
        shot(page, "zone-1280")
        axe(page, "zone")
        candidates = mission_candidates(page)
        check(bool(candidates), "zone: an open mission or one under a prerequisite")
        check("under a prerequisite" in shown(page), "zone: missions under a story prerequisite")
        mission = candidates[0]
        mission_id = mission.rsplit("/", 1)[1]
        page.goto(ADMIN + mission)
        before = page.text_content("#state-mission")
        check("open" in before or "under a prerequisite" in before, f"mission: open before the window ({before!r})")
        shot(page, "mission-1280")
        axe(page, "mission")
        note(f"mission of the test: {mission_id} ({page.title()})")

        # 3. Rules: empty list, forge rejection, window closed, then reopened.
        page.goto(ADMIN + "/missions/rules")
        check("No rule yet" in shown(page), "rules: empty list")
        shot(page, "rules-empty-1280")
        check(rules_status()["present"] is False, "game port: no rule at the start")

        page.goto(ADMIN + f"/missions/rules/window?mission={mission_id}")
        page.fill("#rule-id", "a b")
        submit(page, "button[name=op][value=save]")
        content = shown(page)
        check("A rule id must be 1-64 letters" in content and "Nothing was written" in content, "rejection: message of the forge")
        check(rules_status()["present"] is False, "rejection: nothing is written")
        shot(page, "window-rejected-1280")

        page.fill("#rule-id", WINDOW)
        page.fill("#rule-close", "2020-01-01T00:00")
        page.fill("#rule-message", "Closed by the W6 test.")
        submit(page, "button.btn-blue[name=op][value=check]")
        content = shown(page)
        check("Preview" in content and "ended" in content and "added" in content, "dry-run validation: preview, window ended")
        shot(page, "window-preview-1280")
        axe(page, "window")
        t0 = time.time()
        submit(page, "button[name=op][value=save]")
        check("done=saved" in page.url, f"write: {page.url}")
        delay, st = wait_rules(page, lambda s: s["present"] and s["counts"]["schedules"] == 1 and not s["error"])
        closed_sha = st.get("sha256")
        check(delay is not None, f"game port: window reloaded ({st})")
        page.goto(ADMIN + mission)
        state = page.text_content("#state-mission")
        check("closed" in state and WINDOW in state, f"mission closed by the window: {state!r}")
        closed_after = time.time() - t0
        check(closed_after < 2.0 + 1.0, f"closing seen in {closed_after:.2f} s")
        note(f"window written: reloaded by the game in {delay:.2f} s (forgeStatus.php, sha {closed_sha}); mission {mission_id} read closed {closed_after:.2f} s after the click")
        shot(page, "mission-closed-1280")
        page.goto(ADMIN + "/missions/rules")
        shot(page, "rules-1280")
        axe(page, "rules")

        page.goto(ADMIN + f"/missions/rules/window?id={WINDOW}")
        page.fill("#rule-close", "")
        t0 = time.time()
        submit(page, "button[name=op][value=save]")
        check("done=saved" in page.url, f"reopening: {page.url}")
        delay, st = wait_rules(page, lambda s: s["present"] and s["sha256"] != closed_sha and not s["error"])
        check(delay is not None, f"game port: reopened window reloaded ({st})")
        page.goto(ADMIN + mission)
        state = page.text_content("#state-mission")
        check(("open" in state or "under a prerequisite" in state) and "closed" not in state, f"mission reopened: {state!r}")
        opened_after = time.time() - t0
        check(opened_after < 2.0 + 1.0, f"reopening seen in {opened_after:.2f} s")
        note(f"window reopened: reloaded by the game in {delay:.2f} s; mission read open {opened_after:.2f} s after the click")

        # 4. Other forms, simulator, Vortex, calendar.
        page.goto(ADMIN + "/missions/rules?at=2019-06-01T00:00")
        check("(simulation)" in shown(page), "date simulator")
        shot(page, "rules-simulation-1280")
        page.goto(ADMIN + f"/missions/rules/condition?mission={mission_id}")
        shot(page, "condition-1280")
        axe(page, "condition")
        page.goto(ADMIN + f"/missions/rules/squad?mission={mission_id}")
        shot(page, "squad-1280")
        axe(page, "squad")
        page.goto(ADMIN + "/missions/vortex?day=all")
        check("Rotation (" in shown(page) and "Editable days" in shown(page), "Vortex: matrix")
        shot(page, "vortex-1280")
        axe(page, "vortex")
        fights(page, candidates)
        rewards_id = rewards(page, mission_id)
        vortex_edit = vortex(page)
        open_points(page, zone)
        page.goto(ADMIN + "/calendar?details=1")
        content = page.content()
        check("Game weeks" in shown(page) and WINDOW in content and 'class="current"' in content, "calendar: weeks and window")
        shot(page, "calendar-1280")
        axe(page, "calendar")
        page.goto(ADMIN + "/calendar?details=1&at=2027-01-31T12:00")
        check("simulated date" in shown(page), "see the game at")
        shot(page, "calendar-au-1280")
        state = ctx.storage_state()

        # 5. Tablet and mobile.
        pages = [("tree", "/missions"), ("land", "/missions?land=99"), ("zone", zone), ("mission", mission),
                 ("rules", "/missions/rules"), ("window", f"/missions/rules/window?id={WINDOW}"),
                 ("squad", "/missions/rules/squad"), ("vortex", "/missions/vortex"), ("calendar", "/calendar"),
                 ("combats", f"/missions/battles?mission={mission_id}"), ("rewards", f"/missions/rewards/{rewards_id}"),
                 ("vortex-modifier", vortex_edit), ("land-1", "/missions?land=1"), ("vortex-week", "/missions/vortex?day=all")]
        long_pages = ("land", "land-1", "zone", "vortex", "vortex-week")
        for width, height, mobile in ((768, 1024, False), (375, 812, True)):
            c2 = context(width, height, mobile, state)
            p2 = c2.new_page()
            for name, path in pages:
                p2.goto(ADMIN + path)
                no_horizontal_scroll(p2, f"{name} at {width} px")
                shot(p2, f"{name}-{width}")
                if mobile and name in long_pages:
                    tall = p2.evaluate("document.documentElement.scrollHeight")
                    note(f"height of page {name} at 375 px: {tall} px")
                    check(tall <= 16000, f"{name} at 375 px: page of {tall} px")
            if mobile:
                p2.goto(ADMIN + "/missions/rules")
                axe(p2, "rules (mobile)")
                p2.goto(ADMIN + "/calendar")
                axe(p2, "calendar (mobile)")
                p2.goto(ADMIN + f"/missions/battles?mission={mission_id}")
                axe(p2, "battles (mobile)")
                p2.goto(ADMIN + vortex_edit)
                axe(p2, "vortex, edit (mobile)")
                p2.goto(ADMIN + zone)
                axe(p2, "zone (mobile)")
            c2.close()
        browser.close()
    return finish()


def finish(name="report"):
    with open(os.path.join(OUT, f"{PREFIX}{name}.json"), "w") as f:
        json.dump(report, f, ensure_ascii=False, indent=1)
    print(f"{len(failures)} failure(s)", flush=True)
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
