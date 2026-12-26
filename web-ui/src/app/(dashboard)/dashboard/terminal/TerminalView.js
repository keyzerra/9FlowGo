"use client";

import { useEffect, useRef, useState } from "react";
import PropTypes from "prop-types";
import { Terminal } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import { WebLinksAddon } from "@xterm/addon-web-links";
import "@xterm/xterm/css/xterm.css";
import { useTheme } from "@/shared/hooks/useTheme";

// The glass panel shows through, so the background stays transparent.
const DARK = {
  background: "#00000000", foreground: "#e8e6dc", cursor: "#e8e6dc", cursorAccent: "#12211f",
  selectionBackground: "#5f968066",
  black: "#1b2b29", red: "#f0a08c", green: "#9fc7b0", yellow: "#e3c77a",
  blue: "#9cc5df", magenta: "#d3b0d8", cyan: "#8fd0cb", white: "#d9d6c8",
  brightBlack: "#7f9793", brightRed: "#f7b9a9", brightGreen: "#b9dcc7", brightYellow: "#f0da9c",
  brightBlue: "#b8d8ec", brightMagenta: "#e4c9e8", brightCyan: "#aee3df", brightWhite: "#f4f2ea",
};
const LIGHT = {
  background: "#00000000", foreground: "#1d3c3a", cursor: "#1d3c3a", cursorAccent: "#f4f2ea",
  selectionBackground: "#86b39b66",
  black: "#1d3c3a", red: "#a4482f", green: "#2f7a57", yellow: "#8a5a0b",
  blue: "#2f6587", magenta: "#7d4a86", cyan: "#1f716c", white: "#6b7f7b",
  brightBlack: "#5b736f", brightRed: "#b8553a", brightGreen: "#38805f", brightYellow: "#8f6414",
  brightBlue: "#3d6f8a", brightMagenta: "#8b5894", brightCyan: "#2b7a75", brightWhite: "#46605d",
};

// Prompt themes draw their symbols with a Nerd Font: use one if installed.
const FONTS = "'JetBrains Mono', 'JetBrainsMono Nerd Font', 'JetBrainsMono NF', 'MesloLGS NF', 'MesloLGS Nerd Font', 'FiraCode Nerd Font', "
  + "'Hack Nerd Font', 'CaskaydiaCove Nerd Font', 'Iosevka Nerd Font Mono', 'Iosevka Nerd Font', 'Symbols Nerd Font Mono', 'Symbols Nerd Font', ui-monospace, SFMono-Regular, Menlo, Consolas, monospace";

// Commands sent from the input, by terminal: kept while the page is away.
const histories = new Map();
const HISTORY_MAX = 200;

// Keys the input passes on: as they are, or only while it is empty.
const CTRL_KEYS = { c: "\x03", d: "\x04", l: "\x0c", z: "\x1a" };
const EMPTY_KEYS = { Backspace: "\x7f", Escape: "\x1b" };

// Some password prompts (sudo with asterisks) look like a shell prompt to the
// terminal, so their text counts too.
const SECRET_PROMPT = /(password|passphrase|passcode|kata sandi|\bpin\b)[^:]*:\s*\**$/i;

const RETRY_MS = 2000;
const NOTE = { policy: "Signed out.", away: "This terminal was opened in another window.", lost: "Connection lost. Reconnecting…", gone: "This terminal has ended." };

export default function TerminalView({ tab, active, onEnded }) {
  const host = useRef(null);
  const term = useRef(null);
  const refit = useRef(() => {});
  const input = useRef(null);
  const sendRef = useRef(() => false);
  const recall = useRef(-1); // position in the history, -1 = a new command
  const [draft, setDraft] = useState("");
  const [direct, setDirect] = useState(false); // a full-screen program reads the keys
  const [noEcho, setNoEcho] = useState(false); // typed text is not shown: a password
  const [asked, setAsked] = useState(false); // the last line asks for a password
  const secret = noEcho || asked;
  const { isDark } = useTheme();
  const theme = isDark ? DARK : LIGHT;
  const firstTheme = useRef(theme);

  useEffect(() => {
    const t = new Terminal({
      allowTransparency: true,
      cursorBlink: true,
      cursorInactiveStyle: "none", // the input below has the cursor
      fontFamily: FONTS,
      fontSize: 13,
      lineHeight: 1.2,
      scrollback: 5000,
      theme: firstTheme.current,
    });
    const fit = new FitAddon();
    t.loadAddon(fit);
    t.loadAddon(new WebLinksAddon((e, uri) => window.open(uri, "_blank", "noopener,noreferrer")));
    t.open(host.current);
    term.current = t;

    // Ctrl+C belongs to the shell, so copy and paste use Shift like other
    // terminals. Paste is the browser's own.
    t.attachCustomKeyEventHandler((e) => {
      // Text typed over the output belongs in the input; arrows, Enter and
      // the like still reach a program's menu directly.
      if (e.type === "keydown" && e.key.length === 1 && !e.ctrlKey && !e.altKey && !e.metaKey && t.buffer.active.type === "normal") {
        input.current?.focus();
        return false;
      }
      if (!e.ctrlKey || !e.shiftKey || e.altKey) return true;
      if (e.code === "KeyC") {
        e.preventDefault();
        if (e.type === "keydown" && t.hasSelection()) {
          // Browsers offer the clipboard API only on https and localhost.
          if (navigator.clipboard) navigator.clipboard.writeText(t.getSelection()).catch(() => {});
          else document.execCommand("copy");
        }
        return false;
      }
      return e.code !== "KeyV";
    });

    const encoder = new TextEncoder();
    let ws = null;
    let live = false;
    let ended = false;
    let disposed = false;
    let retry = 0;

    const send = (data) => {
      if (!live || ws?.readyState !== WebSocket.OPEN) return false;
      ws.send(data);
      return true;
    };
    sendRef.current = (text) => send(encoder.encode(text));
    const sendSize = () => {
      if (live && ws?.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ type: "resize", cols: t.cols, rows: t.rows }));
    };
    refit.current = () => {
      if (live && host.current?.clientWidth) fit.fit(); // hidden tabs have no size
    };
    const note = (text) => t.write(`\r\n\x1b[2m${text}\x1b[0m\r\n`);

    const connect = () => {
      const scheme = window.location.protocol === "https:" ? "wss" : "ws";
      const sock = new WebSocket(`${scheme}://${window.location.host}/api/terminal/${tab.id}/ws`);
      ws = sock;
      sock.binaryType = "arraybuffer";
      live = false;
      setNoEcho(false);
      sock.onopen = () => {
        t.reset(); // the server sends the earlier output again
      };
      sock.onmessage = (e) => {
        if (typeof e.data !== "string") return t.write(new Uint8Array(e.data));
        const msg = JSON.parse(e.data);
        // The earlier output only lines up in the window it was drawn for.
        if (msg.type === "size") t.resize(msg.cols, msg.rows);
        // Only once the earlier output is drawn: xterm answers the queries in
        // it, and the shell already had those answers.
        if (msg.type === "live") t.write("", () => {
          live = true;
          refit.current(); // tells the shell when the size changed
        });
        if (msg.type === "secret") setNoEcho(msg.on);
        if (msg.type === "exit") {
          ended = true;
          note(`Process exited (${msg.code}).`);
          onEnded(tab);
        }
      };
      sock.onclose = async (e) => {
        if (disposed || ended || ws !== sock) return;
        live = false;
        if (e.code === 1008) return note(NOTE.policy);
        if (e.code === 1001 && e.reason) return note(NOTE.away);
        const open = await fetch("/api/terminal").then((r) => (r.ok ? r.json() : null)).catch(() => null);
        if (disposed) return;
        if (open && !open.sessions.some((s) => s.id === tab.id)) return note(NOTE.gone);
        if (!retry) note(NOTE.lost);
        retry = setTimeout(connect, RETRY_MS);
      };
    };

    t.onData((d) => send(encoder.encode(d)));
    t.onBinary((d) => send(Uint8Array.from(d, (c) => c.charCodeAt(0))));
    t.onResize(sendSize);
    t.onWriteParsed(() => {
      const b = t.buffer.active;
      const line = b.getLine(b.baseY + b.cursorY)?.translateToString(true) || "";
      setAsked(b.type === "normal" && SECRET_PROMPT.test(line));
    });
    t.buffer.onBufferChange((b) => setDirect(b.type === "alternate"));
    const observer = new ResizeObserver(() => refit.current());
    observer.observe(host.current);
    connect();

    return () => {
      disposed = true;
      clearTimeout(retry);
      observer.disconnect();
      ws?.close();
      t.dispose();
      term.current = null;
    };
  }, [tab, onEnded]);

  useEffect(() => {
    if (term.current) term.current.options.theme = theme;
  }, [theme]);

  useEffect(() => {
    if (!active) return;
    refit.current();
    if (direct) term.current?.focus();
    else input.current?.focus();
  }, [active, direct]);

  // The input grows with a command of several lines.
  useEffect(() => {
    const el = input.current;
    if (!el) return;
    el.style.height = "auto";
    el.style.height = `${el.scrollHeight}px`;
  }, [draft, active]);

  const submit = () => {
    const text = draft.replace(/\r?\n/g, "\r");
    const pasted = text.includes("\r") && term.current?.modes.bracketedPasteMode;
    if (!sendRef.current(`${pasted ? `\x1b[200~${text}\x1b[201~` : text}\r`)) return;
    if (!secret && draft.trim()) {
      const past = (histories.get(tab.id) || []).filter((c) => c !== draft);
      histories.set(tab.id, [...past, draft].slice(-HISTORY_MAX));
    }
    recall.current = -1;
    setDraft("");
    term.current?.scrollToBottom();
  };

  // Up and Down walk the history from the first and last line of the input.
  const walk = (el, step) => {
    if (secret) return false;
    const past = histories.get(tab.id) || [];
    const edge = step < 0 ? el.value.slice(0, el.selectionStart) : el.value.slice(el.selectionEnd);
    if (edge.includes("\n")) return false;
    const from = recall.current < 0 ? past.length : recall.current;
    const to = from + step;
    if (to < 0 || to > past.length) return false;
    recall.current = to === past.length ? -1 : to;
    setDraft(past[to] || "");
    return true;
  };

  const onKeyDown = (e) => {
    if (e.nativeEvent.isComposing) return;
    const el = e.currentTarget;
    const plain = !e.ctrlKey && !e.altKey && !e.metaKey;
    let done = false;
    if (e.key === "Enter" && !e.shiftKey) {
      submit();
      done = true;
    } else if (plain && !e.shiftKey && (e.key === "ArrowUp" || e.key === "ArrowDown")) {
      done = walk(el, e.key === "ArrowUp" ? -1 : 1);
    } else if (plain && !e.shiftKey && e.key === "Tab" && draft && !secret) {
      // The shell completes: the text moves to its prompt, to go on from there.
      if (sendRef.current(`${draft}\t`)) setDraft("");
      done = true;
    } else if (plain && !draft && EMPTY_KEYS[e.key]) {
      sendRef.current(EMPTY_KEYS[e.key]);
      done = true;
    } else if (e.ctrlKey && !e.shiftKey && !e.altKey && CTRL_KEYS[e.key]) {
      const copying = e.key === "c" && el.selectionStart !== el.selectionEnd;
      if (!copying && (e.key !== "d" || !draft)) {
        sendRef.current(CTRL_KEYS[e.key]);
        if (e.key === "c") setDraft("");
        done = true;
      }
    }
    if (done) e.preventDefault();
  };

  const interrupt = () => {
    sendRef.current("\x03");
    if (!direct) input.current?.focus();
  };

  let hint = "Type a command, then press Enter";
  if (secret) hint = "Type the password, then press Enter";
  if (direct) hint = "This program reads the keyboard directly: type in the output above";

  return (
    <div className="kz-term-view" hidden={!active}>
      <div className="kz-term-out" role="group" aria-label="Terminal output">
        <div ref={host} className="kz-term-host" data-i18n-skip />
      </div>
      <div className={`kz-term-in ${direct ? "is-direct" : ""}`}>
        <span className="material-symbols-outlined kz-term-mark" aria-hidden="true">{secret ? "lock" : "chevron_right"}</span>
        <textarea
          ref={input}
          rows={1}
          value={draft}
          onChange={(e) => { recall.current = -1; setDraft(e.target.value); }}
          onKeyDown={onKeyDown}
          disabled={direct}
          placeholder={hint}
          aria-label="Terminal input"
          className={secret ? "is-secret" : ""}
          autoComplete="off"
          autoCorrect="off"
          autoCapitalize="off"
          spellCheck={false}
          data-i18n-skip
        />
        <button type="button" onClick={interrupt} title="Stop (Ctrl+C)" aria-label="Stop the running command">
          <span className="material-symbols-outlined" aria-hidden="true">stop_circle</span>
        </button>
        <button type="button" className="is-send" onClick={() => { submit(); input.current?.focus(); }} disabled={direct} title="Send (Enter)" aria-label="Send">
          <span className="material-symbols-outlined" aria-hidden="true">send</span>
        </button>
      </div>
    </div>
  );
}

TerminalView.propTypes = {
  tab: PropTypes.shape({ id: PropTypes.string.isRequired, createdAt: PropTypes.string }).isRequired,
  active: PropTypes.bool,
  onEnded: PropTypes.func.isRequired,
};
