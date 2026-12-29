"""Installs, starts and removes the tools of the CLI Tools page for real.

    python check-tools.py ./9flow-go [tool ...]

9FlowGo runs with a home folder of its own, so that nothing of the user's is
used or changed; on Windows only the PATH of the user gets one more folder.
Each tool must answer --version through the command it was given, also in a new
terminal, and leave nothing behind but its own settings.
"""
import http.cookiejar, json, os, re, shutil, subprocess, sys, tempfile, time, urllib.error, urllib.request

WIN = os.name == "nt"
PORT = int(os.environ.get("CHECK_PORT", "20178"))
BASE = f"http://127.0.0.1:{PORT}"
binary, wanted = os.path.abspath(sys.argv[1]), sys.argv[2:]
root = tempfile.mkdtemp(prefix="flowgo-tools-", dir=os.environ.get("CHECK_DIR"))
home = os.path.join(root, "home dir")  # with a space, as many Windows users have
env = {k: v for k, v in os.environ.items() if k not in ("ADMIN_TOKEN", "INITIAL_PASSWORD", "HERMES_HOME", "ZDOTDIR")}
env.update(HOME=home, USERPROFILE=home, DATA_DIR=os.path.join(root, "data"), PORT=str(PORT), API_KEY_SECRET="check",
           XDG_CONFIG_HOME=os.path.join(home, ".config"), XDG_DATA_HOME=os.path.join(home, ".local", "share"),
           XDG_CACHE_HOME=os.path.join(home, ".cache"), XDG_STATE_HOME=os.path.join(home, ".local", "state"))
if WIN:
    env.update(LOCALAPPDATA=os.path.join(home, "AppData", "Local"), APPDATA=os.path.join(home, "AppData", "Roaming"))
    for k in ("LOCALAPPDATA", "APPDATA"): os.makedirs(env[k])
else:
    env["SHELL"] = shutil.which("bash")
os.makedirs(env["DATA_DIR"]); os.makedirs(home, exist_ok=True)
if not WIN:  # a new account, whose PATH lacks ~/.local/bin
    for rc in (".bashrc", ".bash_profile"): open(os.path.join(home, rc), "w").write("[ -f ~/.bashrc ] && . ~/.bashrc\n" if rc == ".bash_profile" and sys.platform != "darwin" else "")

opener = urllib.request.build_opener(urllib.request.ProxyHandler({}), urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))
def call(method, path, body=None):
    req = urllib.request.Request(BASE + path, method=method, data=None if body is None else json.dumps(body).encode(), headers={"Content-Type": "application/json", "Origin": BASE})
    try:
        with opener.open(req, timeout=60) as r: return r.status, json.load(r)
    except urllib.error.HTTPError as e: return e.code, json.loads(e.read() or b"{}")

def files():
    skip = os.path.join(env["DATA_DIR"], "")
    return {os.path.join(d, f) for d, _, fs in os.walk(root) for f in fs if not os.path.join(d, "").startswith(skip) or os.sep + "tools" + os.sep in os.path.join(d, "")}

def state(tool): return call("GET", "/api/cli-tools/installer?tool=" + tool)[1]["tools"][tool]
def act(tool, action, data=False):
    code, out = call("POST", "/api/cli-tools/installer", {"tool": tool, "action": action, "data": data})
    if code != 202: raise AssertionError(f"{action}: {code} {out.get('error')}")
    until = time.time() + 1500
    while time.time() < until:
        st = state(tool)
        job = st.get("job")
        if not job: return st
        if not job["running"]:
            log = os.path.join(env["DATA_DIR"], "tools", "logs", tool + ".log")
            tail = open(log, encoding="utf-8", errors="replace").read()[-2500:] if os.path.exists(log) else ""
            raise AssertionError(f"{action}: {job['error']}\n{tail}")
        time.sleep(0.5)
    raise AssertionError(action + " takes too long")

def version(command, **kw):
    p = subprocess.run(command, env={k: v for k, v in env.items() if k != "PORT"}, cwd=home, capture_output=True, text=True, encoding="utf-8", errors="replace", timeout=180, stdin=subprocess.DEVNULL, **kw)
    out = (p.stdout + p.stderr).strip()
    if p.returncode or not re.search(r"\d+\.\d+", out): raise AssertionError(f"{command} ended with {p.returncode}: {out[-600:]}")
    return re.search(r"\d+(\.\d+)+\S*", out).group()

def odysseus():
    """Installed, stopped, started, removed with its data."""
    def do(want=200, **body):
        code, out = call("POST", "/api/cli-tools/odysseus-local", body)
        if code != want: raise AssertionError(f"{body['action']}: {code} {out.get('error')}")
        return out
    t0 = time.time()
    out = do(action="install", username="admin", password="only-for-this-check")
    while out["local"]["job"]["running"]:
        time.sleep(2); out = call("GET", "/api/cli-tools/odysseus-settings")[1]
        if time.time() - t0 > 1500: raise AssertionError("the installation takes too long")
    if out["local"]["job"].get("error") or not out["connected"]:
        log = os.path.join(env["DATA_DIR"], "odysseus", "install.log")
        tail = open(log, encoding="utf-8", errors="replace").read()[-3000:] if os.path.exists(log) else ""
        raise AssertionError(f"{out['local']['job']}\n{tail}")
    took = time.time() - t0
    assert not do(action="stop")["running"], "it still runs"
    assert do(action="start")["connected"], "the sign-in is lost"
    code, v = call("GET", "/api/cli-tools/odysseus-local?latest=1")
    assert code == 200 and not v["newer"], f"just installed, but: {v}"
    out, t1 = do(action="update"), time.time()
    while out["local"]["job"]["running"]:
        time.sleep(2); out = call("GET", "/api/cli-tools/odysseus-settings")[1]
        if time.time() - t1 > 1500: raise AssertionError("the update takes too long")
    if out["local"]["job"].get("error") or not out["connected"]: raise AssertionError(f"update: {out}")
    out = do(action="uninstall", data=True)
    assert not out["local"]["installed"] and not os.path.exists(os.path.join(home, "odysseus")), "its folder is still there"
    print(f"OK   odysseus installed in {took:.0f}s, stopped, started, updated and removed", flush=True)

server = subprocess.Popen([binary, "serve"], env=env, stdout=open(os.path.join(root, "server.log"), "w"), stderr=subprocess.STDOUT)
failed = []
try:
    for _ in range(60):
        try: urllib.request.urlopen(BASE + "/health", timeout=2); break
        except OSError: time.sleep(0.5)
    assert call("POST", "/api/auth/login", {"password": "123456"})[0] == 200, "login"
    tools = call("GET", "/api/cli-tools/installer")[1]["tools"]
    todo = wanted or sorted(t for t, s in tools.items() if s["kind"] in ("install", "extension")) + ["odysseus"]
    before, done = files(), {}
    if "odysseus" in todo:
        todo.remove("odysseus")
        try: odysseus()
        except Exception as e: failed.append("odysseus"); print(f"FAIL odysseus: {e}", flush=True)
    for tool in todo:
        t0 = time.time()
        try:
            if tools[tool].get("reason"): print(f"SKIP {tool}: {tools[tool]['reason']}", flush=True); continue
            st = act(tool, "install"); done[tool] = st
            took = time.time() - t0
            assert st["installed"] and st["managed"] and st.get("version"), st
            code, v = call("GET", "/api/cli-tools/installer?latest=" + tool)
            assert code == 200 and not v["newer"], f"just installed, but: {v}"
            if st["kind"] == "extension": print(f"OK   install   {tool} {st['version']} in {took:.0f}s", flush=True); continue
            seen = version(["cmd", "/c", "call", st["path"], "--version"] if WIN else [st["path"], "--version"])
            for c in st["commands"]:  # as in a new terminal
                if not WIN: version([env["SHELL"], "-lic", c + " --version"])
                elif tool != "hermes": version(["powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", f"& (Join-Path $env:LOCALAPPDATA 'Programs\\9FlowGo\\{c}.cmd') --version"])
            print(f"OK   install   {tool} {st['version']} in {took:.0f}s, says {seen}", flush=True)
        except Exception as e:
            failed.append(tool); print(f"FAIL install   {tool}: {e}", flush=True)
    if "crush" in done:  # an update keeps it working
        try:
            act("crush", "update"); version(["cmd", "/c", "call", done["crush"]["path"], "--version"] if WIN else [done["crush"]["path"], "--version"])
            print("OK   update    crush", flush=True)
        except Exception as e: failed.append("crush"); print(f"FAIL update    crush: {e}", flush=True)
    for tool, was in done.items():
        try:
            st = act(tool, "uninstall", data=True)
            left = call("GET", "/api/cli-tools/installer?data=" + tool)[1]["data"]
            assert not left, f"its data is still there: {left}"
            assert not st["installed"] and not os.path.exists(was.get("path", "-")), f"still there: {st}"
            print(f"OK   uninstall {tool}", flush=True)
        except Exception as e:
            failed.append(tool); print(f"FAIL uninstall {tool}: {e}", flush=True)
    left = sorted(files() - before)
    if [f for f in left if os.sep + "tools" + os.sep in f and f.startswith(env["DATA_DIR"])]: failed.append("the tools folder"); print("FAIL the tools folder is still there")
    print("what is left of them all:"); size = {}
    for f in left:
        top = os.sep.join(os.path.relpath(f, home).split(os.sep)[:3 if WIN or ".local" in f or ".config" in f or ".cache" in f else 1])
        if os.path.exists(f): size[top] = size.get(top, 0) + os.path.getsize(f)
    for top, n in sorted(size.items()): print(f"  {top} ({n / 1e6:.1f} MB)")
finally:
    server.terminate(); server.wait(20)
    if not os.environ.get("CHECK_KEEP"): shutil.rmtree(root, ignore_errors=True)
print("failed: " + ", ".join(failed) if failed else "all good")
sys.exit(bool(failed))
