#!/usr/bin/env python3
"""Measures 9Router and 9FlowGo under the same conditions (Linux only).

    (cd bench && go build -o bench .)      # the fake provider and the load generator
    python3 bench/run.py --flowgo ./9flow-go --orig ../9router [--node /path/to/node] [--rounds 3]

--orig is a 9Router folder after "npm install && npm run build". On Node.js 24 and newer 9Router
skips better-sqlite3 for the database library built into Node.js; try both and compare.

Everything runs in a network namespace of its own: loopback only, nothing reaches the internet.
Servers get CPU threads 0-7, the fake provider and the load generator 8-15 (--server-cpus and
--tool-cpus change that). The two take turns, each round starts from empty data, and the median
of the rounds is reported. Results go to bench/results/. What they mean: docs/benchmark.md.
"""
import http.cookiejar, json, os, shutil, signal, statistics, subprocess, sys, time, urllib.error, urllib.request as rq

P = os.path.dirname(os.path.abspath(__file__))
R = os.path.join(P, "results")
BENCH, UP = os.path.join(P, "bench"), "http://127.0.0.1:20451"
PASSWORD = "bench-test-pass"
arg = lambda name, default=None: sys.argv[sys.argv.index(name) + 1] if name in sys.argv else default
SERVER_CPUS, TOOL_CPUS = arg("--server-cpus", "0-7"), arg("--tool-cpus", "8-15")
if not arg("--flowgo") or not arg("--orig"): raise SystemExit(__doc__)

if "--inside" not in sys.argv:  # enter the namespace, bring loopback up, run again
    os.execvp("unshare", ["unshare", "-rn", "sh", "-c", 'ip link set lo up && exec "$0" "$@"', sys.executable, os.path.abspath(__file__), "--inside", *sys.argv[1:]])

ORIG = os.path.join(os.path.abspath(arg("--orig")), ".next", "standalone")
APPS = {
    "9router": dict(port=20427, cwd=ORIG, cmd=[arg("--node", "node"), "custom-server.js"], env={"NODE_ENV": "production", "NEXT_TELEMETRY_DISABLED": "1", "JWT_SECRET": "bench-secret-bench-secret"}),
    "9flowgo": dict(port=20439, cwd=R, cmd=[os.path.abspath(arg("--flowgo"))], env={}),
}

class Client:
    def __init__(s, base):
        s.base, s.jar = base, http.cookiejar.CookieJar()
        s.web = rq.build_opener(rq.ProxyHandler({}), rq.HTTPCookieProcessor(s.jar))
    def go(s, method, path, body=None):
        r = rq.Request(s.base + path, method=method, data=None if body is None else json.dumps(body).encode(), headers={"Content-Type": "application/json"})
        try: return json.loads(s.web.open(r, timeout=60).read() or b"null")
        except urllib.error.HTTPError as e: raise SystemExit(f"{method} {path}: {e.code} {e.read()[:300]}")
    def cookie(s): return "; ".join(f"{c.name}={c.value}" for c in s.jar)

def start(name, cpus=SERVER_CPUS, keep=False):
    """Starts a server and returns (process, ms until it answers, ms until the login page)."""
    a, d = APPS[name], os.path.join(R, "data-" + name)
    if not keep: shutil.rmtree(d, ignore_errors=True)
    os.makedirs(d + "/home/.config", exist_ok=True)
    env = {"PATH": os.environ["PATH"], "HOME": d + "/home", "XDG_CONFIG_HOME": d + "/home/.config", "DATA_DIR": d + "/data", "PORT": str(a["port"]),
           "HOSTNAME": "127.0.0.1", "API_KEY_SECRET": "bench", "INITIAL_PASSWORD": PASSWORD, **a["env"]}
    t0 = time.perf_counter()
    p = subprocess.Popen(["taskset", "-c", cpus, *a["cmd"]], cwd=a["cwd"], env=env, stdout=open(f"{R}/{name}.log", "w"), stderr=subprocess.STDOUT, start_new_session=True)
    web, ready = rq.build_opener(rq.ProxyHandler({})), {}
    for path in ("/api/health", "/login"):
        while True:
            try: web.open(f"http://127.0.0.1:{a['port']}{path}", timeout=30).read(); break
            except OSError:
                if p.poll() is not None or time.perf_counter() - t0 > 60: raise SystemExit(f"{name} did not start, see {R}/{name}.log")
                time.sleep(.004)
        ready[path] = (time.perf_counter() - t0) * 1000
    return p, ready["/api/health"], ready["/login"]

def stop(p):
    os.killpg(p.pid, signal.SIGTERM)
    try: p.wait(10)
    except subprocess.TimeoutExpired: os.killpg(p.pid, signal.SIGKILL); p.wait()

def memory(p):
    """MB of the server and its children; shared pages are counted once (PSS)."""
    kb = 0
    for pid in filter(str.isdigit, os.listdir("/proc")):
        try:
            if os.getpgid(int(pid)) != p.pid: continue
            kb += next(int(l.split()[1]) for l in open(f"/proc/{pid}/smaps_rollup") if l.startswith("Pss:"))
        except (OSError, StopIteration): pass
    return kb / 1024

def load(**k):
    args = [x for n, v in k.items() for x in ([f"-{n}"] if v is True else [f"-{n}", str(v)])]
    r = json.loads(subprocess.run(["taskset", "-c", TOOL_CPUS, BENCH, "load", *args], capture_output=True, text=True, check=True).stdout)
    if r["bad"]: print("   ! bad answers:", r["bad"], r.get("error"), flush=True)
    return r

def bodies():
    """A short chat, and a coding-agent request in Anthropic format with a long history and tools."""
    small = {"model": "bench/m1", "stream": False, "messages": [{"role": "system", "content": "You are helpful."}, {"role": "user", "content": "Say hello."}]}
    code = "\n".join(f"func step{i}(ctx context.Context, in []string) (int, error) {{ return len(in) + {i}, nil }}" for i in range(30))
    msgs = [{"role": "user", "content": "Fix the failing test."}]
    for i in range(20):
        msgs += [{"role": "assistant", "content": [{"type": "text", "text": f"Reading file {i}."}, {"type": "tool_use", "id": f"toolu_{i}", "name": "read_file", "input": {"path": f"pkg/file{i}.go"}}]},
                 {"role": "user", "content": [{"type": "tool_result", "tool_use_id": f"toolu_{i}", "content": code.replace("step", f"f{i}step")}]}]
    tools = [{"name": n, "description": f"Tool {n} of the coding agent. " * 6, "input_schema": {"type": "object", "properties": {"path": {"type": "string"}, "text": {"type": "string"}}, "required": ["path"]}}
             for n in ("read_file", "write_file", "run", "search", "list", "patch", "fetch", "plan")]
    agent = {"model": "bench/m1", "stream": True, "max_tokens": 4000, "system": "You are a coding agent. " * 100, "messages": msgs, "tools": tools}
    out = {}
    for n, b in (("small", small), ("agent", agent)):
        out[n] = f"{R}/{n}.json"; json.dump(b, open(out[n], "w"))
    return out

def prepare(name):
    c = Client(f"http://127.0.0.1:{APPS[name]['port']}")
    c.go("POST", "/api/auth/login", {"password": PASSWORD})
    key = c.go("POST", "/api/keys", {"name": "bench"})["key"]
    node = c.go("POST", "/api/provider-nodes", {"name": "bench", "prefix": "bench", "type": "openai-compatible", "apiType": "chat", "baseUrl": UP + "/v1"})["node"]["id"]
    c.go("POST", "/api/providers", {"provider": node, "apiKey": "sk-1", "name": "bench1", "priority": 1})
    return c, key

def measure(name, B):
    base, r = f"http://127.0.0.1:{APPS[name]['port']}", {}
    starts = []
    for i in range(3):  # the first start creates the database, the next ones find it
        p, health, login = start(name, keep=i > 0)
        if i < 2: stop(p)
        starts.append((health, login))
    r["start_first_ms"], r["start_ms"] = starts[0][0], starts[2][0]
    r["login_ms"] = starts[2][1]
    c, key = prepare(name)
    chat = dict(url=base + "/v1/chat/completions", key=key, body=B["small"], want="Hello from the bench")
    agent = dict(url=base + "/v1/messages", key=key, body=B["agent"], want="piece39", stream=True)
    time.sleep(8); r["mem_idle"] = memory(p)
    load(**chat, n=1500, c=16); load(**agent, n=60, c=8)  # warm up: compiled code, open connections
    r["chat_1"] = load(**chat, n=1000, c=1)
    r["chat_64"] = load(**chat, n=6000, c=64)
    r["agent_1"] = load(**agent, n=25, c=1)
    r["agent_100"] = load(**agent, n=1000, c=100)
    r["mem_load"] = memory(p)
    ck = c.cookie()
    for k, path in (("page_usage", "/dashboard/usage"), ("api_stats", "/api/usage/stats?period=today"), ("api_providers", "/api/providers"), ("api_settings", "/api/settings")):
        path = path + "/" if name == "9flowgo" and k == "page_usage" else path  # its own address, without a redirect
        load(url=base + path, cookie=ck, get=True, n=20, c=1)
        r[k] = load(url=base + path, cookie=ck, get=True, n=200, c=1)
    stop(p)
    p, *_ = start(name, cpus="0"); c, key = prepare(name); chat["key"] = key  # one CPU core, as on a small server
    load(**chat, n=800, c=16); r["chat_64_1cpu"] = load(**chat, n=2000, c=64); stop(p)
    return r

def main():
    os.makedirs(R, exist_ok=True); B = bodies(); rounds = int(arg("--rounds", "3")); all_ = {n: [] for n in APPS}
    up = subprocess.Popen(["taskset", "-c", TOOL_CPUS, BENCH, "upstream", "127.0.0.1:20451"])
    try:
        time.sleep(.5); assert up.poll() is None
        direct = {"chat_1": load(url=UP + "/v1/chat/completions", body=B["small"], want="Hello", n=1000, c=1), "agent_1": load(url=UP + "/v1/messages", body=B["agent"], want="piece39", stream=True, n=25, c=1),
                  "chat_64": load(url=UP + "/v1/chat/completions", body=B["small"], want="Hello", n=6000, c=64)}
        for i in range(rounds):
            for name in (APPS if i % 2 == 0 else reversed(APPS)):
                t = time.time(); all_[name].append(measure(name, B)); print(f"round {i+1} {name} done in {time.time()-t:.0f}s", flush=True)
    finally: up.kill()
    med = lambda vals: {k: med([v[k] for v in vals if k in v]) for k in vals[0] if k != "error"} if isinstance(vals[0], dict) else statistics.median(vals)
    out = {"direct": direct, "median": {n: med(v) for n, v in all_.items()}, "rounds": all_}
    json.dump(out, open(f"{R}/results.json", "w"), indent=1)
    show(out)

def show(out):
    a, b = out["median"]["9router"], out["median"]["9flowgo"]; d = out["direct"]
    rows = [("start, empty data (ms)", "start_first_ms"), ("start (ms)", "start_ms"), ("login page after start (ms)", "login_ms"), ("memory idle (MB)", "mem_idle"), ("memory after load (MB)", "mem_load")]
    line = lambda n, x, y, lo, hi: print(f"{n:38} {x:10.1f} {y:10.1f}   {lo}  {hi}")
    get = lambda r, k: r[k[0]][k[1]] if isinstance(k, tuple) else r[k]
    rows += [(f"{s} {m}", (s, m)) for s in ("chat_1", "chat_64", "chat_64_1cpu", "agent_1", "agent_100", "page_usage", "api_stats", "api_providers", "api_settings") for m in ("p50", "p95", "p99", "rps", "ttft50", "ttft95", "bytes") if m in a[s]]
    print(f"{'':38} {'9router':>10} {'9flowgo':>10}   range over rounds")
    for n, k in rows:
        rng = [f"{min(v):.1f}-{max(v):.1f}" for v in ([get(r, k) for r in out["rounds"][app]] for app in ("9router", "9flowgo"))]
        line(n, get(a, k), get(b, k), *rng)
    print("direct to the fake provider:", {k: {m: round(v[m], 2) for m in ("p50", "rps", "ttft50") if m in v} for k, v in d.items()})
    print("bad answers:", {app: sum(v.get("bad", 0) for r in out["rounds"][app] for v in r.values() if isinstance(v, dict)) for app in out["rounds"]})

main()
