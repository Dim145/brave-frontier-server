"""Phase 0 mitmproxy addon: records and decrypts the client <-> server traffic.

mitmdump runs as a reverse proxy in front of the "oracle" server. For each exchange, one JSON
line is appended to <corpus_dir>/session-<date>.jsonl:
  - game requests (POST .../action.php): header, body and response decrypted (AES-128-ECB,
    key specific to each request ID, read from analysis/global_requests.tsv);
  - discovery (/dls): SREE response decrypted (AES-128-CBC);
  - files (/content, /mst): only path, status and size (not the content).
The raw flows are also kept by mitmdump (-w) so that everything can be reprocessed.

The passwords of player accounts (docs/accounts.md) are masked before writing
(masquer). Run on its own, the script masks a corpus already written (redact). The raw flows
(-w, phase 0 only) are not masked.

Started by docker/phase0/compose.yaml; depends only on mitmproxy and cryptography
(already present in the official mitmproxy image).
"""
import base64
import csv
import json
import os
import re
import sys
import time
from pathlib import Path

from cryptography.hazmat.primitives import padding
from cryptography.hazmat.primitives.ciphers import Cipher, algorithms, modes
from mitmproxy import ctx, http

DLS_KEY = b'7410958164354871'
DLS_IV = b'Bfw4encrypedPass'
HEADER, BODY, ERROR, PAYLOAD, REQ_ID = 'F4q6i9xe', 'a3vSYuq2', 'b5PH6mZa', 'Kn51uR4Y', 'Hhgi79M1'

# Passwords not to write in clear: 4WSu1irc in game bodies (the Password field
# of every packet: TransferCodeCheck and Transfer on the request side, UserInfo on the response side)
# and the fields of the Account page. A non-empty value becomes MASK; an empty value
# stays empty, to show that the client sent nothing.
MASK = '<masqué>'
PASSWORD_KEY = '4WSu1irc'
PASSWORD_FIELDS = ('password', 'old_password', 'confirm')
_FORM_PASSWORD = re.compile(r'(^|[&?])(' + '|'.join(PASSWORD_FIELDS) + r')=([^&#]+)')
_JSON_PASSWORD = re.compile(r'("' + PASSWORD_KEY + r'"\s*:\s*")([^"]+)(")')


def _unpad(data: bytes) -> bytes:
    unpadder = padding.PKCS7(128).unpadder()
    return unpadder.update(data) + unpadder.finalize()


def aes_ecb_decrypt(b64: str, key: str) -> bytes:
    k = key.encode()[:16].ljust(16, b'\0')
    d = Cipher(algorithms.AES(k), modes.ECB()).decryptor()
    return _unpad(d.update(base64.b64decode(b64)) + d.finalize())


def aes_cbc_decrypt(b64: str) -> bytes:
    d = Cipher(algorithms.AES(DLS_KEY), modes.CBC(DLS_IV)).decryptor()
    return _unpad(d.update(base64.b64decode(b64)) + d.finalize())


def try_json(raw: bytes):
    try:
        return json.loads(raw.removesuffix(b'\0'))  # E61: final zero byte of the game answers
    except (ValueError, UnicodeDecodeError):
        return {'_raw': raw.decode('utf-8', 'replace')[:4000]}


def _mask_key(node, key_name: str) -> None:
    """Replaces in place, at any depth, the non-empty text value of the key key_name."""
    if isinstance(node, dict):
        for k, v in node.items():
            if k == key_name and isinstance(v, str) and v:
                node[k] = MASK
            else:
                _mask_key(v, key_name)
    elif isinstance(node, list):
        for v in node:
            _mask_key(v, key_name)


def _masquer_form(text: str) -> str:
    """The password fields of a form or of a URL (…&password=…)."""
    return _FORM_PASSWORD.sub(lambda m: f'{m[1]}{m[2]}={MASK}', text)


def _mask_game_body(doc, class_: str) -> None:
    if not isinstance(doc, dict):
        return
    body = doc.get(BODY)
    _mask_key(body, PASSWORD_KEY)
    if isinstance(body, dict) and isinstance(body.get('_raw'), str):  # decrypted, but not JSON
        body['_raw'] = _JSON_PASSWORD.sub(lambda m: m[1] + MASK + m[3], body['_raw'])
    # Decryption failed: the body stays encrypted, with a known key (global_requests.tsv).
    if '_decrypt_error' in doc and 'Transfer' in class_ and isinstance(body, dict) and PAYLOAD in body:
        body[PAYLOAD] = MASK


def masquer(entry: dict) -> dict:
    """Removes the passwords from a corpus line, in place, and returns it."""
    if isinstance(entry.get('path'), str):
        entry['path'] = _masquer_form(entry['path'])
    if entry.get('kind') == 'game':
        for side in ('request', 'response'):
            _mask_game_body(entry.get(side), entry.get('req_class') or '')
    elif entry.get('kind') == 'other' and isinstance(entry.get('request'), dict):
        req = entry['request']
        if isinstance(req.get('_raw'), str):
            req['_raw'] = _masquer_form(req['_raw'])
        else:
            for field in PASSWORD_FIELDS:
                _mask_key(req, field)
    return entry


class Capture:
    def __init__(self) -> None:
        self.keys: dict[str, tuple[str, str]] = {}
        self.out = None
        self.seq = 0

    def load(self, loader) -> None:
        loader.add_option('keys_tsv', str, '/keys/global_requests.tsv', 'table ID -> AES key')
        loader.add_option('corpus_dir', str, '/corpus', 'output directory of the corpus')

    def configure(self, updates) -> None:
        if 'keys_tsv' in updates:
            with open(ctx.options.keys_tsv, newline='', encoding='utf-8') as f:
                for row in csv.DictReader(f, delimiter='\t'):
                    rid, key = row.get('request_id'), row.get('aes_key')
                    if rid and key:
                        # Several classes can share an ID (e.g. MfZyu1q9: Initialize, URLMst…)
                        classes = self.keys.get(rid, ('', key))[0]
                        self.keys[rid] = ('|'.join(filter(None, [classes, row['class']])), key)
            ctx.log.info(f'capture: {len(self.keys)} request keys loaded')
        if 'corpus_dir' in updates:
            out_dir = Path(ctx.options.corpus_dir)
            out_dir.mkdir(parents=True, exist_ok=True)
            self.out = open(out_dir / time.strftime('session-%Y%m%d-%H%M%S.jsonl'), 'a', encoding='utf-8')

    def _decrypt_envelope(self, raw: bytes, req_id: str | None):
        doc = try_json(raw)
        if not isinstance(doc, dict):
            return doc, req_id
        req_id = req_id or (doc.get(HEADER) or {}).get(REQ_ID)
        body = doc.get(BODY)
        if isinstance(body, dict) and isinstance(body.get(PAYLOAD), str) and req_id in self.keys:
            try:
                doc = {**doc, BODY: try_json(aes_ecb_decrypt(body[PAYLOAD], self.keys[req_id][1]))}
            except Exception as exc:  # keep the raw trace if decryption fails
                doc = {**doc, '_decrypt_error': repr(exc)}
        return doc, req_id

    def response(self, flow: http.HTTPFlow) -> None:
        self.seq += 1
        path = flow.request.path.split('?', 1)[0].replace('//', '/')
        entry = {'seq': self.seq, 't': round(flow.request.timestamp_start, 3), 'method': flow.request.method,
                 'path': flow.request.path, 'status': flow.response.status_code,
                 'req_size': len(flow.request.raw_content or b''), 'resp_size': len(flow.response.raw_content or b'')}
        if path.startswith(('/content/', '/mst/')) or path.endswith(('.png', '.jpg', '.csv', '.dat', '.mp3', '.zip')):
            entry['kind'] = 'asset'
        elif path.startswith('/dls'):
            entry['kind'] = 'dls'
            entry['query'] = flow.request.query.fields if flow.request.query else []
            resp = try_json(flow.response.content or b'')
            if isinstance(resp, dict) and isinstance(resp.get('SREE'), str):
                try:
                    resp = {'SREE': try_json(aes_cbc_decrypt(resp['SREE']))}
                except Exception as exc:
                    resp = {**resp, '_decrypt_error': repr(exc)}
            entry['response'] = resp
        elif flow.request.method == 'POST' and path.endswith('.php'):
            entry['kind'] = 'game'
            req, req_id = self._decrypt_envelope(flow.request.content or b'', None)
            resp, _ = self._decrypt_envelope(flow.response.content or b'', req_id)
            entry.update(req_id=req_id, req_class=self.keys.get(req_id, ('?',))[0], request=req, response=resp)
        else:
            entry['kind'] = 'other'
            entry['request'] = try_json(flow.request.content or b'') if flow.request.content else None
            entry['response'] = try_json(flow.response.content or b'') if flow.response.content else None
        masquer(entry)
        if self.out:
            self.out.write(json.dumps(entry, ensure_ascii=False) + '\n')
            self.out.flush()


addons = [Capture()]


def redact(paths: list[str]) -> None:
    """Masks the passwords of corpus files already written, in place. Only the lines
    where masquer changes something are rewritten; the others stay byte-identical."""
    indices = (PASSWORD_KEY, *PASSWORD_FIELDS, '_decrypt_error')
    for file_path in paths:
        src = Path(file_path)
        tmp = src.with_name(src.name + '.caviardage')
        lines = changed = 0
        with open(src, encoding='utf-8') as f, open(tmp, 'w', encoding='utf-8') as out:
            for line in f:
                lines += 1
                if any(i in line for i in indices):
                    try:
                        entry = json.loads(line)
                    except ValueError:
                        entry = None
                    if isinstance(entry, dict):
                        before = json.dumps(entry, ensure_ascii=False)
                        after = json.dumps(masquer(entry), ensure_ascii=False)
                        if after != before:
                            changed += 1
                            line = after + '\n'
                out.write(line)
        st = src.stat()
        os.utime(tmp, ns=(st.st_atime_ns, st.st_mtime_ns))
        os.replace(tmp, src)
        print(f'{src}: {lines} lines, {changed} masked')


if __name__ == '__main__':
    # In the mitmproxy image (which has the dependencies), with capture stopped (it writes the file):
    #   docker run --rm -i --entrypoint python3 -v "$PWD/data/corpus-go:/corpus" \
    #       mitmproxy/mitmproxy:12.3.1 - --redact /corpus/session-….jsonl < scripts/capture_addon.py
    if len(sys.argv) < 3 or sys.argv[1] != '--redact':
        sys.exit('usage: capture_addon.py --redact FILE.jsonl…')
    redact(sys.argv[2:])
