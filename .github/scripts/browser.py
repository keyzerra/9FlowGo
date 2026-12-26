"""Drives a hidden Chrome, Edge or Brave over its debugging port."""
import base64, json, os, shutil, socket, struct, subprocess, tempfile, time, urllib.request

class Browser:
    def __init__(self, program, port=20975, width=1280, height=900):
        self.profile = tempfile.mkdtemp(prefix="9flow-go-browser-")
        self.process = subprocess.Popen([program, "--headless=new", f"--remote-debugging-port={port}", f"--user-data-dir={self.profile}", "--no-first-run", "--no-default-browser-check",
                                         "--no-sandbox", "--disable-gpu", "--hide-scrollbars", f"--window-size={width},{height}", "about:blank"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        web, end = urllib.request.build_opener(urllib.request.ProxyHandler({})), time.time() + 60
        while True:
            try:
                page = next(p for p in json.loads(web.open(f"http://127.0.0.1:{port}/json", timeout=5).read()) if p["type"] == "page")
                break
            except (OSError, StopIteration):
                if time.time() > end: self.close(); raise AssertionError("the browser does not start") from None
                time.sleep(.2)
        path = page["webSocketDebuggerUrl"].split(str(port), 1)[1]
        self.sock, self.id = socket.create_connection(("127.0.0.1", port), timeout=60), 0
        self.sock.sendall((f"GET {path} HTTP/1.1\r\nHost: 127.0.0.1:{port}\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Version: 13\r\n"
                           f"Sec-WebSocket-Key: {base64.b64encode(os.urandom(16)).decode()}\r\n\r\n").encode())
        self.stream = self.sock.makefile("rb")
        assert b" 101 " in self.stream.readline(), "the browser refuses the connection"
        while self.stream.readline().strip(): pass
        self.errors = []
        self.send("Page.enable"); self.send("Runtime.enable")
        self.send("Emulation.setDeviceMetricsOverride", width=width, height=height, deviceScaleFactor=1, mobile=False)

    def message(self):
        text = b""
        while True:
            first, size = self.stream.read(2)
            size &= 127
            if size > 125: size = struct.unpack(">H" if size == 126 else ">Q", self.stream.read(2 if size == 126 else 8))[0]
            text += self.stream.read(size)
            if first & 128: return json.loads(text) if first & 15 in (0, 1) else {}

    def send(self, method, **params):
        self.id += 1
        data, mask = json.dumps({"id": self.id, "method": method, "params": params}).encode(), os.urandom(4)
        size = bytes([128 | len(data)]) if len(data) < 126 else bytes([254]) + struct.pack(">H", len(data)) if len(data) < 65536 else bytes([255]) + struct.pack(">Q", len(data))
        self.sock.sendall(b"\x81" + size + mask + bytes(b ^ mask[i % 4] for i, b in enumerate(data)))
        while True:
            m = self.message()
            if m.get("method") == "Runtime.exceptionThrown": self.errors.append(m["params"]["exceptionDetails"].get("exception", {}).get("description", "error")[:300])
            if m.get("id") == self.id:
                assert "error" not in m, f"{method}: {m.get('error')}"
                return m["result"]

    def js(self, code):
        r = self.send("Runtime.evaluate", expression=code, awaitPromise=True, returnByValue=True)
        assert "exceptionDetails" not in r, r.get("exceptionDetails")
        return r["result"].get("value")

    def wait(self, code, seconds=40):
        end = time.time() + seconds
        while True:
            try:
                if self.js(code): return
            except AssertionError: pass  # the page is changing
            if time.time() > end: raise AssertionError(f"waited {seconds} s for {code} on {self.js('location.href')}: {self.js('document.body.innerText')[:300]!r}")
            time.sleep(.2)

    def go(self, url): self.send("Page.navigate", url=url)

    def shot(self, path):
        with open(path, "wb") as f: f.write(base64.b64decode(self.send("Page.captureScreenshot", format="png")["data"]))

    def close(self):
        self.process.terminate()
        try: self.process.wait(20)
        except subprocess.TimeoutExpired: self.process.kill()
        shutil.rmtree(self.profile, ignore_errors=True)
