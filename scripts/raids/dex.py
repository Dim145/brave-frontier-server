"""Guild raids (docs/guild-raids.md, batch R2): Java fix of the patched APK.

The client's only lock for guild raids is the Pusher WebSocket host, hard-coded
in the Java library (PusherOptions: ws.pusherapp.com, 443, TLS); ProGuard removed
setHost and the other settings from it. This fix, applied to the smali of classes.dex:

  1. com/pusher/client/PusherOptions: a method bfServer(host, port, tls) that sets its private
     fields host, wsPort, wssPort and encrypted;
  2. sg/gumi/bravefrontier/BraveFrontierPusher: initialize keeps the authentication address
     (https://<API host>/bf/pusher/pres-auth.php, built by the game) in a field, then,
     right after setAuthorizer, bfPointToApiHost derives host, port and scheme from it and calls bfServer;
  3. sg/gumi/bravefrontier/BraveFrontierJNI.getDeviceModel: "_bfrt1" appended to the device name
     (iN7buP0j), the signal that makes the server give the Pusher key.

This is the "bfrt1" contract of the Gradle client (client/, BraveFrontierPusher.pointToApiHost).
Every anchor point is checked: a classes.dex that is not the 2.19.6.0 one is rejected.
"""
import shutil
import subprocess
import tempfile
from pathlib import Path

SIGNAL = '_bfrt1'

PUSHER_OPTIONS = 'com/pusher/client/PusherOptions.smali'
PUSHER = 'sg/gumi/bravefrontier/BraveFrontierPusher.smali'
JNI = 'sg/gumi/bravefrontier/BraveFrontierJNI.smali'

BF_SERVER = '''
.method public bfServer(Ljava/lang/String;IZ)V
    .locals 0

    iput-object p1, p0, Lcom/pusher/client/PusherOptions;->host:Ljava/lang/String;

    iput p2, p0, Lcom/pusher/client/PusherOptions;->wsPort:I

    iput p2, p0, Lcom/pusher/client/PusherOptions;->wssPort:I

    iput-boolean p3, p0, Lcom/pusher/client/PusherOptions;->encrypted:Z

    return-void
.end method
'''

POINT_TO_API_HOST = '''
.method static bfPointToApiHost(Lcom/pusher/client/PusherOptions;)V
    .locals 4

    sget-object v0, Lsg/gumi/bravefrontier/BraveFrontierPusher;->bfEndPoint:Ljava/lang/String;

    if-eqz v0, :bf_fin

    :try_start_bf
    new-instance v1, Ljava/net/URL;

    invoke-direct {v1, v0}, Ljava/net/URL;-><init>(Ljava/lang/String;)V

    invoke-virtual {v1}, Ljava/net/URL;->getProtocol()Ljava/lang/String;

    move-result-object v0

    const-string v2, "https"

    invoke-virtual {v2, v0}, Ljava/lang/String;->equalsIgnoreCase(Ljava/lang/String;)Z

    move-result v2

    invoke-virtual {v1}, Ljava/net/URL;->getPort()I

    move-result v3

    const/4 v0, -0x1

    if-ne v3, v0, :bf_port

    invoke-virtual {v1}, Ljava/net/URL;->getDefaultPort()I

    move-result v3

    :bf_port
    invoke-virtual {v1}, Ljava/net/URL;->getHost()Ljava/lang/String;

    move-result-object v0

    invoke-virtual {p0, v0, v3, v2}, Lcom/pusher/client/PusherOptions;->bfServer(Ljava/lang/String;IZ)V
    :try_end_bf
    .catch Ljava/lang/Exception; {:try_start_bf .. :try_end_bf} :bf_erreur

    :bf_fin
    return-void

    :bf_erreur
    move-exception v0

    return-void
.end method
'''


def _replace_once(text: str, old: str, new: str, where: str) -> str:
    if text.count(old) != 1:
        raise SystemExit(f'--raids: anchor point not found or found several times in {where}: {old.strip()[:80]!r}')
    return text.replace(old, new)


def _method(text: str, signature: str, where: str) -> tuple[int, int]:
    start = text.find('.method ' + signature)
    if start < 0:
        raise SystemExit(f'--raids: method {signature} missing from {where}')
    end = text.find('.end method', start)
    return start, end


def patch_smali(root: Path) -> None:
    """Applies the three fixes to the decompiled smali under root."""
    # 1. PusherOptions.bfServer.
    p = root / PUSHER_OPTIONS
    t = p.read_text()
    for field in ('.field private encrypted:Z', '.field private host:Ljava/lang/String;',
                  '.field private wsPort:I', '.field private wssPort:I'):
        if field not in t:
            raise SystemExit(f'--raids: {field} missing from {PUSHER_OPTIONS}')
    if 'bfServer' in t:
        raise SystemExit(f'--raids: {PUSHER_OPTIONS} already patched')
    p.write_text(t.rstrip('\n') + '\n' + BF_SERVER)

    # 2. BraveFrontierPusher: field, remembering the address, call after setAuthorizer, method.
    p = root / PUSHER
    t = p.read_text()
    t = _replace_once(t, '.field private static authorizer:Lcom/pusher/client/Authorizer;\n',
                      '.field private static authorizer:Lcom/pusher/client/Authorizer;\n\n'
                      '.field private static bfEndPoint:Ljava/lang/String;\n', PUSHER)
    sig = 'public static initialize(Ljava/lang/String;Ljava/lang/String;Ljava/lang/String;Ljava/lang/String;Ljava/lang/String;)V'
    start, end = _method(t, sig, PUSHER)
    body = t[start:end]
    body = _replace_once(body, '    .locals 2\n',
                         '    .locals 2\n\n    sput-object p0, Lsg/gumi/bravefrontier/BraveFrontierPusher;->bfEndPoint:Ljava/lang/String;\n',
                         PUSHER + ' initialize')
    call = ('    invoke-virtual {p0, v0}, Lcom/pusher/client/PusherOptions;->setAuthorizer'
            '(Lcom/pusher/client/Authorizer;)Lcom/pusher/client/PusherOptions;\n')
    body = _replace_once(body, call, call + '\n    invoke-static {p0}, Lsg/gumi/bravefrontier/BraveFrontierPusher;'
                         '->bfPointToApiHost(Lcom/pusher/client/PusherOptions;)V\n', PUSHER + ' initialize')
    t = t[:start] + body + t[end:]
    p.write_text(t.rstrip('\n') + '\n' + POINT_TO_API_HOST)

    # 3. BraveFrontierJNI.getDeviceModel: the signal.
    p = root / JNI
    t = p.read_text()
    start, end = _method(t, 'public static getDeviceModel()Ljava/lang/String;', JNI)
    body = t[start:end]
    if 'Landroid/os/Build$VERSION;->RELEASE' not in body:
        raise SystemExit(f'--raids: unexpected getDeviceModel in {JNI}')
    to_string = '    invoke-virtual {v0}, Ljava/lang/StringBuilder;->toString()Ljava/lang/String;\n'
    body = _replace_once(body, to_string,
                         f'    const-string v1, "{SIGNAL}"\n\n'
                         '    invoke-virtual {v0, v1}, Ljava/lang/StringBuilder;->append(Ljava/lang/String;)Ljava/lang/StringBuilder;\n\n'
                         + to_string, JNI + ' getDeviceModel')
    p.write_text(t[:start] + body + t[end:])


def patch_dex(dex: bytes) -> bytes:
    """Patched classes.dex: baksmali, patch_smali, smali (format 035, like the original)."""
    if dex[:8] != b'dex\n035\0':
        raise SystemExit('--raids: classes.dex of unexpected format (035 expected)')
    for tool in ('baksmali', 'smali'):
        if shutil.which(tool) is None:
            raise SystemExit(f'--raids: {tool} not found (image docker/tools)')
    with tempfile.TemporaryDirectory() as tmp:
        d = Path(tmp)
        (d / 'in.dex').write_bytes(dex)
        subprocess.run(['baksmali', 'd', '--use-locals', str(d / 'in.dex'), '-o', str(d / 'smali')], check=True)
        patch_smali(d / 'smali')
        subprocess.run(['smali', 'a', str(d / 'smali'), '--api', '15', '-o', str(d / 'out.dex')], check=True)
        out = (d / 'out.dex').read_bytes()
    if out[:8] != b'dex\n035\0':
        raise SystemExit('--raids: rebuilt classes.dex of unexpected format')
    return out
