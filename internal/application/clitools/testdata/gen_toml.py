"""Records what Python's tomllib makes of many files: python3 gen_toml.py [count] [out]"""
import gzip, json, random, sys, tomllib
random.seed(11)
r = random.choice
KEYS = ["a", "b", "model", "agents", "x-1", '"q r"', "'s.t'", "9router", "a.b", "a.c", "agents.max", "model_providers.o", 'model_providers."9router"', "b . d", '""', "é", "a..b", "-"]
VALS = ['"s"', "'lit\\x'", '"e\\n\\u00e9\\""', '"bad\\q"', '"""m\nl"""', '"""\n a\\\n   b"""', "'''x'y'''", '"""q""""', "1", "+1_000", "01", "1__0", "0xFf", "0o17", "0b2", "1.5", ".5", "1.", "1e3", "-inf", "nan", "true", "True", "1979-05-27", "1979-05-27T07:32:00Z", "1979-05-27 07:32:00.5-07:00", "07:32:00", "[]", "[1, 2,]", "[ # c\n 1,\n 'a' ]", "[1 2]", "[[1],[{a=1}]]", "{}", "{a=1, b='x'}", "{a.b=1, a.c=2}", "{a=1,}", "{a=1, a=2}", '"open', "", '"tab\there"', "[,]"]
def line():
    k = random.random()
    if k < .12: return r(["", "# note", "  ", "# é \"x\"", "#\x01"]) if random.random() < .97 else "junk"
    if k < .35: return r(["[%s]", "[%s] # c", " [ %s ]"]) % r(KEYS)
    if k < .43: return "[[%s]]" % r(KEYS)
    return r(["%s = %s", "%s=%s", "  %s = %s # c"]) % (r(KEYS), r(VALS))
def shape(v):
    if isinstance(v, dict): return {k: shape(x) for k, x in v.items()}
    if isinstance(v, list): return [shape(x) for x in v]
    return v if isinstance(v, (str, bool)) else None
real = ['# c\nmodel = "gpt-5"\nmodel_providers = { o = { name = "O", base_url = "http://o" } }\nagents.max_threads = 4\n[projects."/home/u/a b"]\ntrust_level = "trusted"\n[mcp_servers.x]\ncommand = "npx"\nargs = [\n  "-y", # yes\n  "x",\n]\nenv = { A = "1" }\n',
        '[[hooks]]\non = "x"\n[[hooks]]\non = "y"\n[hooks.sub]\nz = 1\n[tui]\nnotifications = true\r\n']
out = []
for i in range(int(sys.argv[1]) if len(sys.argv) > 1 else 600):
    t = real[i] if i < len(real) else "\n".join(line() for _ in range(random.randint(1, 7))) + r(["", "\n"])
    try: out.append({"text": t, "value": shape(tomllib.loads(t))})
    except tomllib.TOMLDecodeError: out.append({"text": t})
with gzip.GzipFile(sys.argv[2] if len(sys.argv) > 2 else __file__.replace("gen_toml.py", "toml.json.gz"), "wb", mtime=0) as f: f.write(json.dumps(out).encode())
print(len(out), "files,", sum("value" in o for o in out), "valid")
