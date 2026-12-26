# Benchmark: 9FlowGo and 9Router

9FlowGo 0.1.0 and 9Router 0.6.5, measured on 26 December 2026. Each figure is the median of three rounds; the range over the rounds is in brackets.

## Results

| | 9Router | 9FlowGo |
|---|---|---|
| Start until it answers | 335 ms (334–367) | 17 ms (17–17) |
| Start until the login page is served | 494 ms (490–538) | 53 ms (53–54) |
| Memory, idle | 144 MB (143–144) | 48 MB (46–48) |
| Memory, after the load below | 626 MB (621–642) | 123 MB (117–125) |
| Installed size | about 80 MB, plus Node.js | 38 MB |

**Short chat requests** (OpenAI format, answered at once by the provider)

| | 9Router | 9FlowGo |
|---|---|---|
| One at a time, median | 2.0 ms (1.9–2.0) | 0.5 ms (0.5–0.5) |
| 64 at a time | 619 requests/s (613–627) | 2,671 requests/s (2,667–2,713) |
| 64 at a time, median / slowest 1% | 100 ms / 140 ms | 22 ms / 36 ms |
| 64 at a time, one CPU core | 517 requests/s (508–519) | 2,202 requests/s (2,199–2,214) |

**Coding-agent requests** (Anthropic format with 40 messages and 8 tools, translated to an OpenAI-format provider, streamed)

| | 9Router | 9FlowGo |
|---|---|---|
| One at a time, first text | 7.9 ms (7.5–8.4) | 6.6 ms (6.5–6.6) |
| 100 at a time, first text, median | 85 ms (83–93) | 30 ms (14–31) |
| 100 at a time, whole answer, median / slowest 1% | 271 ms / 1,069 ms | 219 ms / 293 ms |

The provider itself takes 197 ms to stream one of these answers.

**Dashboard**

| | 9Router | 9FlowGo |
|---|---|---|
| Provider list (API) | 0.8 ms | 0.1 ms |
| Settings (API) | 0.8 ms | 0.2 ms |
| Usage totals over 8,600 requests (API) | **28 ms** | 33 ms |
| Providers page, first visit: first paint | 112–148 ms | 112–144 ms |
| Providers page, first visit: download | **1.2 MB** | 1.5 MB |
| Providers page, next visit: download | 90 KB | 66 KB |

No request failed on either side.

## What this means

- The router adds little to the time of a single request in both applications. A real model takes hundreds of milliseconds or more to answer, so **one person sending one request at a time will hardly notice a difference in speed**.
- The difference shows in memory, start-up time, and when many requests run at once, for example several coding agents or a small shared server.
- Pages open equally fast on the same computer. 9FlowGo is slightly slower at adding up usage totals, and its first visit downloads more.

## How it was measured

- Intel Core i5-12500H, 16 GB of memory, Linux 7.3, CPU governor `powersave`. A normal desktop session was running.
- 9Router ran as its production build (`npm run build`, `node custom-server.js`) on Node.js 26.15. Its recommended version, Node.js 22.24 with `better-sqlite3`, was also measured. It used a little less memory (127 MB idle, 559 MB after load) but was slower (448 requests/s at 64 at a time), so the better overall result is shown.
- 9FlowGo ran as built by `make build`.
- Both used default settings, empty data, the same fake provider, and the same requests in the same order. They took turns, and swapped which went first. Usage recording was on in both.
- Everything ran without internet access. The servers had CPU threads 0–7; the fake provider and the load generator had 8–15.
- Memory is the proportional set size (PSS) of the server and its child processes.
- Page figures come from the built-in browser of a desktop app through a local proxy, with an empty cache. They are two or three samples, not part of the three rounds.

These are results from one computer. Yours will differ, so run it yourself.

## Run it yourself

Linux with Python 3, Go and Node.js:

```bash
git clone https://github.com/decolua/9router.git ../9router
(cd ../9router && npm install && npm run build)

make build
(cd bench && go build -o bench .)
python3 bench/run.py --flowgo ./9flow-go --orig ../9router --rounds 3
```

The report is printed, and every round is kept in `bench/results/results.json`.
