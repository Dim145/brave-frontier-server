"""Browser test of the guided journeys of the admin (docs/web.md § Shell of the admin), Playwright in a container.

Run by scripts/web-e2e-all.sh (flow "journeys"), or by scripts/web-e2e.sh
(BF_E2E_SCRIPT=docker/e2e/journeys.py BF_E2E_PREFIX=journeys- BF_E2E_FILES=docker/e2e/w3.py), on the
Docker network of a fresh stack ("admin" account never logged in, empty overlay). The gift
campaign, the announcement and the themes have their own flows (w10, w9, themes).

Flow (admin in English):
  1. login, forced change; the home page: "To do", the tasks; the menu by task, then "Advanced",
     the choice kept from one page to the next;
  2. searching by task: the command palette (Ctrl+K), then the same words on /search without a
     script; the link "Help on this page" leads to its section of /help;
  3. the summon rotation: two weeks swapped, read back before the write; the board shows it;
  4. going live: the change is named in the top bar and on /restart; undoing the swap;
  5. a unit in the workshop: a model, a name, the steps one by one, the check that says what is
     missing; the draft is on the workshop page;
  6. the next Frontier Hunter: event, Monday, sentence, checks, then written or scheduled;
  7. each of these pages at 375 px (no horizontal scrolling); axe-core at 1280 and 375 px.

Variables: BF_E2E_HOST, BF_E2E_ADMIN_PASSWORD, BF_E2E_NEW_PASSWORD, BF_E2E_PREFIX (journeys-),
BF_E2E_OUT (/out). Exit code 0 if everything passes.
"""
import json
import os
import sys

sys.path.insert(0, "/e2e/docker/e2e")
import w3  # noqa: E402 : relay, screenshots, axe-core
from w3 import ADMIN, axe, check, failures, no_horizontal_scroll, note, report, shot  # noqa: E402

from playwright.sync_api import sync_playwright  # noqa: E402

UNIT = "Journey Test"


def submit(page, selector):
    with page.expect_navigation():
        page.click(selector)


def follow(page, locator):
    with page.expect_navigation():
        locator.click()


def main():
    os.makedirs(w3.OUT, exist_ok=True)
    w3.relay(9091, w3.HOST, 9091)
    with sync_playwright() as pw:
        browser = pw.chromium.launch()

        def context(width, height, mobile=False, state=None, script=True):
            return browser.new_context(viewport={"width": width, "height": height}, device_scale_factor=2 if mobile else 1,
                                       is_mobile=mobile, has_touch=mobile, bypass_csp=True, java_script_enabled=script,
                                       locale="en-US", timezone_id="Europe/Paris", storage_state=state)

        # 1. Login, home page, menu.
        ctx = context(1280, 900)
        page = ctx.new_page()
        errors = []
        page.on("pageerror", lambda e: errors.append(str(e)))
        page.goto(ADMIN + "/login")
        page.fill("#login", "admin")
        page.fill("#password", w3.INITIAL)
        submit(page, "button[type=submit]")
        page.fill("#new", w3.NEW_PASSWORD)
        page.fill("#confirm", w3.NEW_PASSWORD)
        submit(page, "form[action='/password'] button[type=submit]")
        page.goto(ADMIN + "/")
        text = page.inner_text("main")
        check("To do" in text and "What do you want to do?" in text, "home page: the queue or the tasks are missing")
        check(page.locator("main h1").count() == 1, "home page: one main heading expected")
        shot(page, "home-1280")
        menu = ".sidebar nav.nav"
        check(page.locator(f"{menu} details.nav-group").count() >= 5, "menu by task: its groups are missing")
        submit(page, f"{menu} button[name=menu][value=advanced]")
        check(page.locator(f"{menu} button[value=advanced]").get_attribute("aria-pressed") == "true", "menu: \"Advanced\" is not on")
        page.goto(ADMIN + "/gates")
        check(page.locator(f"{menu} button[value=advanced]").get_attribute("aria-pressed") == "true", "menu: the choice is lost on the next page")
        submit(page, f"{menu} button[name=menu][value=tasks]")

        # 2. Search by task, help.
        page.keyboard.press("Control+k")
        box = page.locator("#palette-q")
        box.wait_for(timeout=5000)
        box.fill("give")
        gift = page.locator("dialog.palette[open] [role=option]:has-text('gift')").first
        gift.wait_for(timeout=10000)
        shot(page, "palette-1280", full=False)
        follow(page, gift)
        check("/gifts" in page.url, f"palette: the first task of \"give\" leads to {page.url}")
        plain_ctx = context(1280, 900, state=ctx.storage_state(), script=False)
        plain = plain_ctx.new_page()
        plain.goto(ADMIN + "/search?q=give")
        check(plain.locator("main a[href='/gifts/new']").count() >= 1, "search without a script: the task \"give\" is not found")
        plain_ctx.close()
        page.goto(ADMIN + "/rotation")
        follow(page, page.locator(".band-help a"))
        anchor = page.url.partition("#")[2]
        check("/help#" in page.url and page.locator(f"[id='{anchor}']").count() == 1, f"help: no section at {page.url}")
        shot(page, "help-1280")

        # 3. The rotation: two weeks swapped.
        page.goto(ADMIN + "/rotation")
        before = page.locator(".gt-board > li .gt-tiles").all_inner_texts()
        weeks = page.locator(".gt-board .gt-week a")
        check(weeks.count() > 2, "rotation: no week can be swapped")
        follow(page, weeks.nth(1))
        submit(page, "#edit form[action='/rotation/plan'] button[type=submit]")
        check(page.locator(".readback-text").count() >= 1 and page.locator(".gt-plan > li").count() >= 1, "rotation: the change is not read back")
        shot(page, "rotation-plan-1280")
        plan = page.url
        submit(page, ".savebar .btn-gold")
        check(page.locator(".receipt").count() == 1, f"rotation: no receipt at {page.url}")
        check(page.locator(".gt-board > li .gt-tiles").all_inner_texts() != before, "rotation: the board has not changed")
        shot(page, "rotation-done-1280")

        # 4. Going live: named in the top bar and on the restart page, then undone.
        live = page.context.new_page()
        live.goto(ADMIN + "/")
        check("Going live" in live.locator(".topbar").text_content(), "top bar: \"Going live\" is missing")
        live.goto(ADMIN + "/restart")
        check(live.locator(".gl-list .gl-item").count() >= 1 and "wait" in live.inner_text("#title-wait"), "going live: the change is not listed")
        shot(live, "going-live-1280")
        live.close()
        submit(page, ".receipt button[type=submit]")
        check(page.locator(".gt-board > li .gt-tiles").all_inner_texts() == before, "rotation: Undo does not bring the weeks back")

        # 5. A unit of the workshop, step by step.
        page.goto(ADMIN + "/workshop/unit/new?q=Vargas")
        follow(page, page.locator(".cr-models a").first)
        page.fill("#f-name", UNIT)
        submit(page, ".savebar .btn-gold")
        steps = []
        while "/step/" in page.url and not page.url.split("?")[0].endswith("/check") and len(steps) < 8:
            step = page.url.split("?")[0].rsplit("/", 1)[1]
            check(step not in steps, f"workshop: the step {step} comes back")
            steps.append(step)
            shot(page, f"unit-{step}-1280")
            axe(page, f"unit {step} 1280")
            submit(page, ".savebar .btn-gold")
        check(len(steps) >= 3 and page.url.split("?")[0].endswith("/check"), f"workshop: steps {steps}, then {page.url}")
        check(page.locator("main .checklist").count() >= 1, "workshop: the check has no list")
        unit = page.url.split("?")[0].removeprefix(ADMIN)
        shot(page, "unit-check-1280")
        page.goto(ADMIN + "/workshop")
        check(UNIT in page.inner_text("main"), "workshop: the draft is not on the page")

        # 6. The next Frontier Hunter.
        hunter = "/challenges/frontier-hunter/plan"
        page.goto(ADMIN + hunter)
        page.locator("input[name=event]:not(:checked)").first.check()
        submit(page, ".savebar .btn-gold")
        when = page.url.removeprefix(ADMIN)
        check(page.locator(".readback-text strong").count() >= 1, "hunter: the sentence is missing")
        submit(page, ".savebar .btn-gold")
        verify = page.url.removeprefix(ADMIN)
        check("/plan/check" in verify and page.locator(".checklist").count() >= 1, f"hunter: no check at {page.url}")
        shot(page, "hunter-check-1280")
        submit(page, ".savebar .btn-gold")
        check("/plan/done" in page.url and "And now?" in page.inner_text("main"), f"hunter: after the write {page.url}")
        done = page.url.removeprefix(ADMIN)
        shot(page, "hunter-done-1280")
        check(not errors, f"script errors: {errors[:3]}")

        # 7. Two sizes: scrolling, axe-core.
        paths = [("/", "home"), ("/help", "help"), ("/search?q=give", "search"), ("/rotation", "rotation"),
                 (plan.removeprefix(ADMIN), "rotation plan"), ("/restart", "going live"), ("/workshop", "workshop"),
                 ("/workshop/unit/new", "unit models"), (unit, "unit check"), (hunter, "hunter events"),
                 (when, "hunter date"), (verify, "hunter check"), (done, "hunter done")]
        state = ctx.storage_state()
        for (w, h, mobile) in [(1280, 900, False), (375, 812, True)]:
            sized = context(w, h, mobile, state)
            p = sized.new_page()
            for path, name in paths:
                answer = p.goto(ADMIN + path)
                check(answer.status == 200, f"{name}: status {answer.status}")
                no_horizontal_scroll(p, f"{name} {w}")
                axe(p, f"{name} {w}")
                if mobile:
                    shot(p, f"{name.replace(' ', '-')}-375")
            sized.close()
        note(f"steps of the unit: {', '.join(steps)}")
        browser.close()

    with open(os.path.join(w3.OUT, f"{w3.PREFIX}report.json"), "w", encoding="utf-8") as f:
        json.dump(report, f, ensure_ascii=False, indent=1)
    print(f"{len(report['pages'])} screenshots, {len(failures)} failure(s)", flush=True)
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
