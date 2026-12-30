"""Uses 9FlowGo as a new user would, from installing to uninstalling.

    python check.py DIR [--shots DIR] [--chrome PROGRAM]

DIR holds the releases as GitHub serves them: download/v0.0.1 with an old
version, latest/download with the new one, and tls.crt and tls.key for
127.0.0.1. The computer must trust tls.crt (Linux: this script sees to it).

On GitHub this runs on Linux, macOS and Windows. Elsewhere it works in a home
folder of its own and touches nothing of yours.
"""
import argparse, functools, http.cookiejar, http.server, json, os, platform, re, shutil, ssl, subprocess, sys, tempfile, threading, time
import urllib.error, urllib.request
from browser import Browser

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.dirname(os.path.dirname(HERE))
WINDOWS, MAC = os.name == "nt", sys.platform == "darwin"
PORT, FILES, SECURE, MOCK = 20971, 20972, 20973, 20974
BASE = f"http://127.0.0.1:{PORT}"

ap = argparse.ArgumentParser()
ap.add_argument("dir")
ap.add_argument("--shots", default="shots")
ap.add_argument("--chrome")
args = ap.parse_args()
ROOT = os.path.abspath(args.dir)
for s in (sys.stdout, sys.stderr): s.reconfigure(encoding="utf-8", errors="replace")

env = dict(os.environ)
if not os.environ.get("GITHUB_ACTIONS"):
    if WINDOWS or MAC: sys.exit("Only for GitHub Actions on this system: it would install into your own account.")
    env = {k: env[k] for k in ("PATH", "LANG") if k in env}
    env["HOME"] = tempfile.mkdtemp(prefix="9flow-go-check-")
    env.update(XDG_CONFIG_HOME=env["HOME"] + "/.config", SHELL="/bin/bash")
HOME = env["USERPROFILE" if WINDOWS else "HOME"]
DATA = os.path.join(HOME, ".9flow-go")
APP = os.path.join(env["LOCALAPPDATA"], "Programs", "9FlowGo", "9flow-go.exe") if WINDOWS else os.path.join(HOME, ".local", "bin", "9flow-go")
env.update(PORT=str(PORT), FLOWGO_RELEASES=f"http://127.0.0.1:{FILES}", UPDATE_MANIFEST_URL=f"https://127.0.0.1:{SECURE}/latest/download/update.json", NO_PROXY="127.0.0.1")
if not (WINDOWS or MAC): env["SSL_CERT_FILE"] = os.path.join(ROOT, "tls.crt")

# ---------- what stands in for the outside world

class Quiet(http.server.SimpleHTTPRequestHandler):
    def log_message(self, *a): pass

fetched = []
class Releases(Quiet):
    def do_GET(self): fetched.append(self.path); super().do_GET()

def small_download():
    """The program came as its compressed copy, and only so."""
    got = [p.rsplit("/", 1)[1] for p in fetched if "/9flow-go-" in p]
    fetched.clear()
    assert len(got) == 1 and got[0].endswith(".gz"), got

class Provider(Quiet):
    """An AI service that speaks OpenAI's format."""
    def do_GET(self): self.answer({"data": [{"id": "m1"}]})
    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        usage = {"prompt_tokens": 11, "completion_tokens": 7, "total_tokens": 18}
        if not body.get("stream"):
            return self.answer({"id": "x", "object": "chat.completion", "created": 1, "model": "m1", "usage": usage,
                                "choices": [{"index": 0, "finish_reason": "stop", "message": {"role": "assistant", "content": "pong"}}]})
        self.send_response(200); self.send_header("Content-Type", "text/event-stream"); self.end_headers()
        chunk = lambda d, f=None, **k: ("data: " + json.dumps({"id": "x", "object": "chat.completion.chunk", "created": 1, "model": "m1", "choices": [{"index": 0, "delta": d, "finish_reason": f}], **k}) + "\n\n").encode()
        for part in (chunk({"role": "assistant", "content": "po"}), chunk({"content": "ng"}), chunk({}, "stop", usage=usage), b"data: [DONE]\n\n"): self.wfile.write(part)
    def answer(self, data):
        b = json.dumps(data).encode()
        self.send_response(200); self.send_header("Content-Type", "application/json"); self.send_header("Content-Length", str(len(b))); self.end_headers(); self.wfile.write(b)

def serve(port, handler, tls=False):
    s = http.server.ThreadingHTTPServer(("127.0.0.1", port), handler)
    if tls:
        c = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER); c.load_cert_chain(os.path.join(ROOT, "tls.crt"), os.path.join(ROOT, "tls.key"))
        s.socket = c.wrap_socket(s.socket, server_side=True)
    threading.Thread(target=s.serve_forever, daemon=True).start()

# ---------- helpers

def run(*cmd, ok=True, **more):
    r = subprocess.run(cmd, env={**env, **more}, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=180)
    out = r.stdout.decode("utf-8", "replace").strip()
    if ok and r.returncode: raise AssertionError(f"{' '.join(cmd)[:120]} ended with {r.returncode}:\n{out}")
    return out

def install(**more):
    if WINDOWS: return run("powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", f"Get-Content '{REPO}\\install.ps1' -Raw | Invoke-Expression", **more)
    with open(os.path.join(REPO, "install.sh"), "rb") as f:  # as "curl … | sh" does
        r = subprocess.run(["sh"], stdin=f, env={**env, **more}, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=180)
    if r.returncode: raise AssertionError(r.stdout.decode("utf-8", "replace"))
    return r.stdout.decode("utf-8", "replace")

web = urllib.request.build_opener(urllib.request.ProxyHandler({}), urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))
def call(method, path, body=None, key=None, raw=False):
    h = {"Content-Type": "application/json"}
    if key: h["Authorization"] = "Bearer " + key
    try:
        b = web.open(urllib.request.Request(BASE + path, None if body is None else json.dumps(body).encode(), h, method=method), timeout=120).read()
    except urllib.error.HTTPError as e:
        raise AssertionError(f"{method} {path} = {e.code} {e.read()[:300]}") from None
    return b.decode("utf-8", "replace") if raw else json.loads(b or b"null")

def until(what, test, seconds=40):
    end = time.time() + seconds
    while True:
        try:
            r = test()
            if r: return r
        except (OSError, AssertionError, ValueError): pass
        if time.time() > end: raise AssertionError(f"waited {seconds} s for {what}")
        time.sleep(.2)

def version(): return run(APP, "--version")
def answers(): return call("GET", "/health")["app"] == "9flow-go"
def silent():
    try: return not answers()
    except OSError: return True

log = open(os.path.join(tempfile.gettempdir(), "9flow-go-check.log"), "wb")
def start(command="serve"):
    subprocess.Popen([APP, command], env=env, stdin=subprocess.DEVNULL, stdout=log, stderr=log)
    until("the program to answer", answers)

def stop():
    with open(os.path.join(DATA, "9flow-go.run")) as f: word = json.load(f)["stop"]
    web.open(urllib.request.Request(BASE + "/api/local/stop", b"", {"X-9FlowGo-Stop": word}, method="POST"), timeout=20).read()
    until("the program to end", silent)

def login(): call("POST", "/api/auth/login", {"password": "123456"})

steps = []
def step(name, optional=False):
    def add(f): steps.append((name, optional, f)); return f
    return add

# ---------- the visit

@step("Install an old version")
def _():
    out = install(FLOWGO_VERSION="0.0.1")
    assert version() == "0.0.1", (version(), out)
    small_download()

@step("The command is found in a new terminal")
def _():
    if WINDOWS: got = run("powershell", "-NoProfile", "-Command", "$env:Path = [Environment]::GetEnvironmentVariable('Path','User'); 9flow-go --version")
    elif MAC: got = run("zsh", "-ic", "9flow-go --version", SHELL="/bin/zsh") if "zsh" in env.get("SHELL", "") else run("bash", "-lc", "9flow-go --version")
    else: got = run("bash", "-ic", "9flow-go --version")
    assert "0.0.1" in got, got

@step("Start it, open the dashboard, sign in")
def _():
    start()
    page = call("GET", "/login/", raw=True)
    assert "9FlowGo" in page
    files = re.findall(r'(?:src|href)="(/_next/[^"]+)"', page)
    assert files, "the page loads no scripts"
    for f in files: call("GET", f, raw=True)
    login()
    assert call("GET", "/api/version")["currentVersion"] == "0.0.1"

state = {}
@step("Connect a provider and create an API key")
def _():
    node = call("POST", "/api/provider-nodes", {"type": "openai-compatible", "apiType": "chat", "name": "Mock", "prefix": "mock", "baseUrl": f"http://127.0.0.1:{MOCK}/v1"})["node"]
    call("POST", "/api/providers", {"provider": node["id"], "name": "Mock", "apiKey": "sk-mock"})
    state["key"] = call("POST", "/api/keys", {"name": "check"})["key"]

def chat():
    ask = {"model": "mock/m1", "messages": [{"role": "user", "content": "ping"}]}
    assert call("POST", "/v1/chat/completions", {**ask, "stream": False}, state["key"])["choices"][0]["message"]["content"] == "pong"
    text = call("POST", "/v1/chat/completions", {**ask, "stream": True}, state["key"], raw=True)
    assert "".join(re.findall(r'"content":\s*"(\w+)"', text)) == "pong", text[:400]
    text = call("POST", "/v1/messages", {"model": "mock/m1", "max_tokens": 50, "messages": ask["messages"], "stream": False}, state["key"], raw=True)
    assert "pong" in text and '"type":"message"' in text.replace(" ", ""), text[:400]

@step("Send requests in OpenAI's and Anthropic's format")
def _():
    chat()
    try: call("POST", "/v1/chat/completions", {"model": "mock/m1", "messages": []}, "sk-wrong")
    except AssertionError as e: assert "= 401" in str(e), e
    else: raise AssertionError("a wrong key was accepted")

@step("Set up a coding tool")
def _():
    path = os.path.join(HOME, ".claude", "settings.json")
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w") as f: json.dump({"model": "opus", "env": {"MINE": "1"}}, f)
    run(APP, "connect", BASE, "--api-key", state["key"], "--model", "mock/m1", "--tools", "claude")
    with open(path) as f: got = json.load(f)
    assert str(PORT) in got["env"]["ANTHROPIC_BASE_URL"] and got["env"]["MINE"] == "1", got

@step("Start at login")
def _():
    run(APP, "autostart", "enable")
    assert "true" in run(APP, "autostart", "status")

@step("Restart: accounts, keys and settings are still there")
def _():
    stop(); start(); login(); chat()

@step("Update to the new version")
def _():
    info = until("the new version to be offered", lambda: (v := call("GET", "/api/version"))["hasUpdate"] and v)
    assert info["canSelfUpdate"], info
    said = call("POST", "/api/version/update", raw=True)
    assert '"success":true' in said.replace(" ", ""), said
    until("the new version to answer", lambda: call("GET", "/api/version")["currentVersion"] == info["latestVersion"], 60)
    assert version() == info["latestVersion"]
    small_download()
    chat()

@step("Use the dashboard in a browser")
def _():
    if not args.chrome: return "skipped, no browser"
    os.makedirs(args.shots, exist_ok=True)
    b = Browser(args.chrome)
    try:
        def picture(name):
            time.sleep(1.5)  # the pages move while they open
            out = os.path.join(args.shots, f"{platform.system()}-{platform.machine()}-{name}.png")
            b.shot(out)
            assert os.path.getsize(out) > 20000, f"{name}: the picture is empty"
            broken = b.js("[...document.images].filter(i => i.complete && !i.naturalWidth).map(i => i.src).join(' ')")
            assert not broken, f"{name}: these images do not show: {broken}"
        b.go(BASE + "/login/")
        b.wait("!!document.querySelector('input[type=password]')")
        picture("login")
        b.js("""(() => { const i = document.querySelector('input[type=password]');
            Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(i, '123456');
            i.dispatchEvent(new Event('input', { bubbles: true })); document.querySelector('button[type=submit]').click() })()""")
        b.wait("location.pathname.startsWith('/dashboard')")
        b.wait("!!document.querySelector('.kz-news-list li')")  # once, after the update
        picture("news")
        b.js("document.querySelector('.kz-news-go').click()")
        b.wait("!document.querySelector('.kz-welcome')")
        assert not call("GET", "/api/version/seen")["justUpdated"]
        for name, text in (("endpoint", "check"), ("providers", "Mock"), ("usage", "m1"), ("cli-tools", "Claude Code"), ("profile", "Security")):
            b.go(f"{BASE}/dashboard/{name}/")
            b.wait(f"location.pathname === '/dashboard/{name}/' && document.querySelector('main')?.innerText.includes('{text}')")
            if name != "providers": picture(name)
        assert not b.errors, b.errors[:3]
    finally: b.close()

@step("Use the terminal menu")
def _():
    if WINDOWS: return "skipped, needs a real console"
    import pty, select
    def screen(keys, want):
        pid, fd = pty.fork()
        if pid == 0: os.execvpe(APP, [APP], {**env, "TERM": "xterm-256color"})
        seen, end = b"", time.time() + 30
        def shown():  # only what changes is written, so play it as a terminal does
            rows, y, x = {}, 0, 0
            for codes, kind, text in re.findall(r"\x1b\[([?0-9;]*)([A-Za-z])|([^\x1b])", seen.decode(errors="ignore")):
                if kind == "H": y, x = (int(n or 1) - 1 for n in (codes + ";").split(";")[:2])
                elif kind == "J": rows = {} if codes == "2" else {k: v for k, v in rows.items() if k <= y}
                elif kind == "K": rows[y] = {k: v for k, v in rows.get(y, {}).items() if k < x}
                elif text == "\r": x = 0
                elif text == "\n": y += 1
                elif text: rows.setdefault(y, {})[x] = text; x += 1
            return "\n".join("".join(r.get(i, " ") for i in range(max(r, default=-1) + 1)) for _, r in sorted(rows.items()))
        def read(text):
            nonlocal seen
            while not re.search(text, shown()):
                if time.time() > end: raise AssertionError(f"no {text!r} in\n{shown()}")
                if select.select([fd], [], [], .2)[0]:
                    try: seen += os.read(fd, 65536)
                    except OSError: break
        read("Enter choose")
        for k, text in zip(keys, want): os.write(fd, k.encode()); read(text)
        os.write(fd, b"\x1b"); time.sleep(.3)
        try: os.write(fd, b"\x1b")
        except OSError: pass
        os.close(fd); os.waitpid(pid, 0)
    screen(["\x1b[B", "\r", "123456\r"], ["[\u203a\u00bb] Terminal menu", "Dashboard password", "Combos"])

@step("Run in the system tray", optional=True)
def _():
    stop(); start("tray"); time.sleep(3)
    assert answers()

@step("At login no window stays open")
def _():
    if not WINDOWS: return
    stop()
    # Windows gives a program started at login a console window of its own.
    p = subprocess.Popen([APP, "tray"], env=env, creationflags=subprocess.CREATE_NEW_CONSOLE)
    assert p.wait(20) == 0, p.returncode  # the window closes with it
    until("the program to answer", answers)
    time.sleep(2)
    assert answers(), "it ended with the window"

@step("Uninstall")
def _():
    out = run(APP, "uninstall", "--yes")
    until("the program to be removed", lambda: not os.path.exists(APP) and not os.path.exists(APP + ".old"))
    assert silent(), "still running"
    with open(os.path.join(HOME, ".claude", "settings.json")) as f: got = json.load(f)
    got.pop("hasCompletedOnboarding", None)  # set as 9Router does; Claude Code then skips its welcome
    assert got == {"model": "opus", "env": {"MINE": "1"}}, (got, out)
    assert os.path.exists(os.path.join(DATA, "router.db")), "the data is gone"
    if WINDOWS: assert "9FlowGo" not in run("powershell", "-NoProfile", "-Command", "[Environment]::GetEnvironmentVariable('Path','User')")
    else:
        for rc in (".bashrc", ".bash_profile", ".zshrc", ".profile"):
            p = os.path.join(HOME, rc)
            if os.path.exists(p):
                with open(p) as f: assert "9FlowGo" not in f.read(), rc

@step("Install again: everything is back")
def _():
    install(); install(); start(); login(); chat(); stop()
    run(APP, "uninstall", "--yes", "--delete-data")
    until("the data to be removed", lambda: not os.path.exists(DATA))

def main():
    serve(FILES, functools.partial(Releases, directory=ROOT)); serve(SECURE, functools.partial(Releases, directory=ROOT), tls=True); serve(MOCK, Provider)
    print(f"9FlowGo on {platform.platform()} ({platform.machine()})\n", flush=True)
    rows, failed = [], False
    for name, optional, f in steps:
        t = time.time()
        try: note, mark = f() or "", "ok"
        except Exception as e:  # noqa: BLE001 - every failure is reported the same way
            note, mark = f"{type(e).__name__}: {e}", "warning" if optional else "FAILED"
        print(f"{mark:8}{name} ({time.time() - t:.1f} s){'  ' + note if note else ''}", flush=True)
        rows.append((mark, name, note.splitlines()[0][:200] if note else ""))
        if mark == "warning" and os.environ.get("GITHUB_ACTIONS"): print(f"::warning::{name}: {rows[-1][2]}")
        if mark == "FAILED": failed = True; break  # each step builds on the one before
    if failed:
        log.flush()
        with open(log.name, "rb") as f: print("\nLast messages of the program:\n" + f.read()[-4000:].decode("utf-8", "replace"))
        try: stop()
        except Exception: pass
    if p := os.environ.get("GITHUB_STEP_SUMMARY"):
        with open(p, "a", encoding="utf-8") as f:
            f.write(f"### {platform.platform()} ({platform.machine()})\n\n| | Step | |\n|---|---|---|\n")
            for mark, name, note in rows: f.write(f"| {mark} | {name} | {note.replace('|', '/')} |\n")
    if not os.environ.get("GITHUB_ACTIONS"): shutil.rmtree(HOME, ignore_errors=True)
    print(f"\n{'Something does not work.' if failed else 'Everything works.'}")
    sys.exit(failed)

if __name__ == "__main__": main()
