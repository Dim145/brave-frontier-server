"""Browser test of batch W14, security part: two-factor authentication (TOTP) and sensitive mode.

Run by scripts/web-e2e.sh (BF_E2E_SCRIPT=docker/e2e/w14_security.py) in the pinned Playwright
image, on the Docker network of a fresh stack ("admin" account never logged in). A local TCP
relay shows the admin to the browser as an SSH tunnel would (127.0.0.1:9091).

Flow (real test):
  1. login of the initial account, forced change;
  2. "Two-factor" page: enabling, key read on the page, code computed here (RFC 6238),
     wrong code rejected, recovery codes shown once;
  3. sign-out, two-step login: password, then code; a wrong code is rejected; no page is
     served between the two steps;
  4. the same code replayed (another login, same 30-second step) is rejected; a recovery
     code passes once, and the page counts one less;
  5. gifts: draft of a campaign to everyone, "Send now". If sensitive mode has expired
     (BF_E2E_SENSITIVE_WAIT, in seconds: 610 to wait for it), the password and the code are
     asked for again before the sending;
  6. disabling (sensitive mode), then login without a code;
  7. at 375 px: the code of the login, the enabled page, the "not enabled" state and the
     enabling page (no horizontal scrolling); axe-core on each page;
  8. audit log: each step is there, without key or recovery code.

Variables: BF_E2E_HOST, BF_E2E_ADMIN_PASSWORD, BF_E2E_NEW_PASSWORD, BF_E2E_PREFIX (w14-),
BF_E2E_OUT (/out), BF_E2E_SENSITIVE_WAIT (0). The test password is never written to the
report. Exit code 0 if everything passes.
"""
import base64
import hashlib
import hmac
import json
import os
import socket
import struct
import sys
import threading
import time

from playwright.sync_api import sync_playwright

HOST = os.environ.get("BF_E2E_HOST", "bfserver")
ADMIN = "http://127.0.0.1:9091"
INITIAL = os.environ.get("BF_E2E_ADMIN_PASSWORD", "")
NEW_PASSWORD = os.environ.get("BF_E2E_NEW_PASSWORD", "") or base64.b32encode(os.urandom(15)).decode().lower()
PREFIX = os.environ.get("BF_E2E_PREFIX", "w14-")
OUT = os.environ.get("BF_E2E_OUT", "/out")
AXE = "/vendor/axe.min.js"
SENSITIVE_WAIT = int(os.environ.get("BF_E2E_SENSITIVE_WAIT", "0") or 0)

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
    report["axe"][label] = result
    check(not result, f"axe {label}: {json.dumps(result, ensure_ascii=False)}")


def submit(page, selector):
    with page.expect_navigation():
        page.click(selector)


def confirmed(page, selector):
    """Clicks a button with a confirmation, confirms in the dialog, waits for the next page."""
    page.click(selector)
    page.wait_for_selector("dialog[open] #confirm-ok", timeout=5000)
    with page.expect_navigation():
        page.click("dialog[open] #confirm-ok")


def totp(secret, at=None):
    """The six-digit code of the secret (Base32) at the time at: RFC 6238, SHA-1, 30 s."""
    key = base64.b32decode(secret.replace(" ", "").upper() + "=" * (-len(secret.replace(" ", "")) % 8))
    step = int((time.time() if at is None else at) // 30)
    digest = hmac.new(key, struct.pack(">Q", step), hashlib.sha1).digest()
    off = digest[-1] & 0x0F
    value = struct.unpack(">I", digest[off:off + 4])[0] & 0x7FFFFFFF
    return f"{value % 1000000:06d}"


def next_step():
    """Waits for the next 30-second step: a code passes only once."""
    time.sleep(30 - time.time() % 30 + 1)


def wrong_code(secret):
    return "000000" if totp(secret) != "000000" else "111111"


def login_password(page, password):
    page.goto(ADMIN + "/login")
    page.fill("#login", "admin")
    page.fill("#password", password)
    submit(page, "form[action='/login'] button[type=submit]")


def write_report():
    with open(os.path.join(OUT, f"{PREFIX}report.json"), "w", encoding="utf-8") as f:
        json.dump(report, f, ensure_ascii=False, indent=1)


def main():
    if not INITIAL:
        print("BF_E2E_ADMIN_PASSWORD is missing", flush=True)
        return 2
    relay(9091, HOST, 9091)
    with sync_playwright() as pw:
        browser = pw.chromium.launch()
        # bypass_csp: axe-core is injected by the flow; the server's CSP would forbid it.
        ctx = browser.new_context(viewport={"width": 1280, "height": 900}, locale="en-US", bypass_csp=True)
        page = ctx.new_page()

        # 1. Login of the initial account, forced change.
        login_password(page, INITIAL)
        check("/password" in page.url, f"forced change expected, page {page.url}")
        page.fill("#new", NEW_PASSWORD)
        page.fill("#confirm", NEW_PASSWORD)
        submit(page, "form[action='/password'] button[type=submit]")
        check(page.url.rstrip("/").endswith(":9091") or "ok=password" in page.url, f"dashboard expected, page {page.url}")

        # 2. Enabling.
        page.goto(ADMIN + "/two-factor")
        check("Not enabled for" in page.content(), "Two-factor page: \"not enabled\" state missing")
        shot(page, "df-inactive-1280")
        axe(page, "two-factor not enabled")
        submit(page, "form[action='/two-factor/activate'] button[type=submit]")
        secret = page.inner_text("#key-totp").replace(" ", "")
        check(len(secret) == 32, f"key of {len(secret)} characters")
        check(page.inner_text("#uri-totp").startswith("otpauth://totp/"), "otpauth address missing")
        qr_box = page.locator("svg#qr-totp").bounding_box()
        check(qr_box is not None and qr_box["width"] >= 150 and abs(qr_box["width"] - qr_box["height"]) < 1,
              f"QR code missing or not square: {qr_box}")
        shot(page, "df-activation-1280")
        axe(page, "two-factor enabling")
        page.fill("#code", wrong_code(secret))
        submit(page, "form[action='/two-factor/confirm'] button[type=submit]")
        check("Wrong or already used code" in page.content(), "wrong confirmation code accepted")
        page.fill("#code", totp(secret))
        submit(page, "form[action='/two-factor/confirm'] button[type=submit]")
        codes = [c.strip() for c in page.locator("#backup-codes li").all_inner_texts()]
        check(len(codes) == 10, f"{len(codes)} recovery codes shown")
        shot(page, "df-codes-1280")
        axe(page, "two-factor codes")
        page.goto(ADMIN + "/two-factor")
        body = page.content()
        check("10 of 10" in body and (not codes or codes[0] not in body) and secret[:8] not in body.replace(" ", ""),
              "the page gives the key or the recovery codes again")
        shot(page, "df-active-1280")
        axe(page, "two-factor enabled")

        # 3. Two-step login.
        page.click(".account-btn")
        submit(page, "form[action='/logout'] button[type=submit]")
        next_step()
        login_password(page, NEW_PASSWORD)
        check(page.locator("form[action='/login/code']").count() == 1, "code page missing after the password")
        shot(page, "login-code-1280")
        axe(page, "login code")
        other = ctx.new_page()
        other.goto(ADMIN + "/")
        check("/login" in other.url, f"page served before the code: {other.url}")
        other.close()
        page.fill("#code", wrong_code(secret))
        submit(page, "form[action='/login/code'] button[type=submit]")
        check("Wrong or already used code" in page.content(), "wrong code accepted at login")
        used = totp(secret)
        used_step = int(time.time() // 30)
        page.fill("#code", used)
        submit(page, "form[action='/login/code'] button[type=submit]")
        check(page.locator("form[action='/logout']").count() == 1, f"two-step login: page {page.url}")
        shot(page, "dashboard-1280")

        # 4. Replayed code (same step, another login) rejected; recovery code.
        second = browser.new_context(viewport={"width": 375, "height": 800}, device_scale_factor=2, is_mobile=True, locale="en-US",
                                     bypass_csp=True)
        phone = second.new_page()
        login_password(phone, NEW_PASSWORD)
        shot(phone, "login-code-375")
        no_horizontal_scroll(phone, "login code 375")
        if int(time.time() // 30) == used_step:
            phone.fill("#code", used)
            submit(phone, "form[action='/login/code'] button[type=submit]")
            check("Wrong or already used code" in phone.content(), "replayed code accepted")
        else:
            note("the 30-second step turned before the replay: replay covered by the Go tests")
        phone.fill("#code", codes[0])
        submit(phone, "form[action='/login/code'] button[type=submit]")
        check(phone.locator("form[action='/logout']").count() == 1, f"recovery code rejected: page {phone.url}")
        phone.goto(ADMIN + "/two-factor")
        check("9 of 10" in phone.content(), "recovery code not counted")
        shot(phone, "df-active-375")
        no_horizontal_scroll(phone, "two-factor 375")
        axe(phone, "two-factor enabled 375")
        write_report()

        # 5. Gifts: campaign to everyone, sending (sensitive mode if the password was typed
        # more than 10 minutes ago).
        page.goto(ADMIN + "/gifts/new")
        created = page.evaluate("""async () => {
            const csrf = document.querySelector('input[name=csrf]').value;
            const post = async (url, fields) => {
                const body = new URLSearchParams({csrf, op: 'save', ...fields});
                const r = await fetch(url, {method: 'POST', body, credentials: 'same-origin'});
                return [r.status, r.url];
            };
            const [status, who] = await post('/gifts/new', {title: 'W14 test', description: 'Sorry!', lot0_type: 'gems', lot0_n: '1'});
            if (!who.endsWith('/who')) return [status, who];
            const [, when] = await post(who, {audience: 'all'});
            return post(when, {rhythm: 'now'});
        }""")
        check(created[1].endswith("/check"), f"campaign draft: {created}")
        campaign = created[1]
        if SENSITIVE_WAIT:
            note(f"waiting {SENSITIVE_WAIT} s: end of sensitive mode")
            time.sleep(SENSITIVE_WAIT)
        page.goto(campaign)
        launch = "button[form=gc-send]"
        check(page.locator(launch).count() == 1, "send button missing from the last step")
        submit(page, launch)
        if "/reauth" in page.url:
            check(page.locator("#code").count() == 1, "the re-authentication does not ask for the code")
            shot(page, "reauth-1280")
            axe(page, "re-authentication")
            page.fill("input[type=password]", NEW_PASSWORD)
            page.fill("#code", wrong_code(secret))
            submit(page, "form[action='/reauth'] button[type=submit]")
            check("Wrong password or code" in page.content(), "re-authentication with a wrong code accepted")
            next_step()
            page.fill("input[type=password]", NEW_PASSWORD)
            page.fill("#code", totp(secret))
            submit(page, "form[action='/reauth'] button[type=submit]")
            check("/reauth/resume" in page.url and "Here is what you were about to do" in page.content(),
                  f"kept form expected, page {page.url}")
            shot(page, "reauth-resume-1280")
            axe(page, "kept form")
            report["sensitive_mode_send_to_all"] = "password asked for again, form kept"
            submit(page, "button[name=op][value=send]")
        else:
            check(not SENSITIVE_WAIT, "send to everyone without typing the password again after the wait")
            report["sensitive_mode_send_to_all"] = "session still in sensitive mode: no new password typing"
            note(report["sensitive_mode_send_to_all"])
        check(page.url.endswith("/next"), f"after the sending: page {page.url}")
        shot(page, "gifts-envoi-1280")

        # 6. Disabling (sensitive mode), then login without a code.
        page.goto(ADMIN + "/two-factor")
        confirmed(page, "form[action='/two-factor/deactivate'] button[type=submit]")
        if "/reauth" in page.url:
            next_step()
            page.fill("input[type=password]", NEW_PASSWORD)
            page.fill("#code", totp(secret))
            submit(page, "form[action='/reauth'] button[type=submit]")
            confirmed(page, "form[action='/two-factor/deactivate'] button[type=submit]")
        check("Not enabled for" in page.content(), "two-factor still enabled after the removal")
        shot(page, "df-retire-1280")
        page.click(".account-btn")
        submit(page, "form[action='/logout'] button[type=submit]")
        login_password(page, NEW_PASSWORD)
        check(page.locator("form[action='/logout']").count() == 1 and page.locator("form[action='/login/code']").count() == 0,
              f"login without a code after the removal: page {page.url}")

        # 6 bis. At 375 px: the "not enabled" state, then the enabling page (key and address).
        phone.goto(ADMIN + "/two-factor")
        check("Not enabled for" in phone.content(), "375 px: \"not enabled\" state missing after the removal")
        shot(phone, "df-inactive-375")
        no_horizontal_scroll(phone, "two-factor not enabled 375")
        axe(phone, "two-factor not enabled 375")
        begin = "form[action='/two-factor/activate'] button[type=submit]"
        submit(phone, begin)
        if "/reauth" in phone.url:
            check(phone.locator("#code").count() == 0, "re-authentication: code asked of an account without two-factor")
            phone.fill("input[type=password]", NEW_PASSWORD)
            submit(phone, "form[action='/reauth'] button[type=submit]")
            submit(phone, begin)
        check(phone.locator("#key-totp").count() == 1, f"375 px: enabling page expected, page {phone.url}")
        shot(phone, "df-activation-375")
        no_horizontal_scroll(phone, "two-factor enabling 375")
        axe(phone, "two-factor enabling 375")

        # 7. Audit log: each step is there.
        page.goto(ADMIN + "/audit-log?action=auth.two_factor")
        body = page.content()
        for action in ("auth.two_factor.enable", "auth.two_factor.recovery_code.use", "auth.two_factor.disable"):
            check(action in body, f"audit log: {action} missing")
        check(secret not in body and (not codes or codes[0] not in body), "audit log: secret or recovery code in clear")
        shot(page, "journal-1280")
        browser.close()
    write_report()
    print("failures:", len(failures), flush=True)
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
