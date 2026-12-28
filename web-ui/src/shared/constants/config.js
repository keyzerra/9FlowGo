import pkg from "../../../package.json" with { type: "json" };

// App configuration
export const APP_CONFIG = {
  name: "9FlowGo",
  description: "High Performance AI Routing Infrastructure",
  version: pkg.version,
};

// GitHub configuration
// The dashboard's CSP (webui.go) names the address fetched here.
export const GITHUB_CONFIG = {
  repoUrl: "https://github.com/keyzerra/9FlowGo",
  changelogUrl: "https://raw.githubusercontent.com/keyzerra/9FlowGo/refs/heads/main/CHANGELOG.md",
};

// Who makes 9FlowGo, named on the login page and in Settings.
export const AUTHOR_CONFIG = {
  name: "Keyzerra",
  url: "https://keyzerra.com",
};

// Where the Donate window leads. Its QR code is in donateQr.js.
export const DONATE_CONFIG = {
  url: "https://saweria.co/keyzerra",
};

// The port 9FlowGo listens on unless told otherwise.
export const UPDATER_CONFIG = {
  appPort: 20128,
};

// Where programs on this computer reach 9FlowGo: the port of this page when it
// is opened from here, since PORT and --port can change it.
export function localBaseUrl() {
  if (typeof window !== "undefined" && /^(localhost|127\.\d+\.\d+\.\d+|\[::1\])$/.test(window.location.hostname)) {
    return `http://127.0.0.1:${window.location.port || 80}`;
  }
  return `http://127.0.0.1:${UPDATER_CONFIG.appPort}`;
}

// Theme configuration
export const THEME_CONFIG = {
  storageKey: "theme",
  defaultTheme: "system", // "light" | "dark" | "system"
};

// Subscription
export const SUBSCRIPTION_CONFIG = {
  price: 1.0,
  currency: "USD",
  interval: "month",
  planName: "Pro Plan",
};

// API endpoints
export const API_ENDPOINTS = {
  users: "/api/users",
  providers: "/api/providers",
  payments: "/api/payments",
  auth: "/api/auth",
};

export const CONSOLE_LOG_CONFIG = {
  maxLines: 200,
  pollIntervalMs: 1000,
};

// Client-side store TTL: how long fetched data stays fresh before re-fetching
export const CLIENT_STORE_TTL_MS = 60000;

// Quota auto-ping: keep 5h windows warm by sending a tiny request right after reset.
export const QUOTA_AUTOPING_CONFIG = {
  tickIntervalMs: 60000,                // scheduler tick
  pingLeadMs: 5000,                     // fire once reset passes (within tolerance)
  refreshAheadMs: 300000,               // refetch usage when within 5min of reset
  failureCooldownMs: 900000,            // avoid failed ping spam while upstream/auth is unhealthy
  providers: {
    claude: {
      settingsKey: "claudeAutoPing",    // preserve existing settings contract
      quotaKey: "session (5h)",         // quota key returned by usage handler
      pingModel: "claude-haiku-4-5-20251001",
      pingText: "hi",
      pingMaxTokens: 1,
    },
    codex: {
      settingsKey: "codexAutoPing",
      quotaKey: "session",
      pingWhenResetAtSlides: true,
      resetAtDriftMs: 30000,
      minPingIntervalMs: 600000,
      skipWhenBlockingQuotaExhausted: true,
      // gpt-5.6-terra is the lightweight model for auto-pinging Codex 5h reset window.
      pingModel: "gpt-5.6-terra",
      pingText: "hi",
      pingInstructions: "Reply with OK.",
      pingReasoningEffort: "none",
    },
  },
};
