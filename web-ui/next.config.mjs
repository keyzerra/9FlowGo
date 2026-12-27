import { readFileSync } from "node:fs";
import { PHASE_DEVELOPMENT_SERVER } from "next/constants.js";

// 9FlowGo dashboard: the original 9router UI, exported as static files and
// embedded in the Go binary. Every /api and /v1 call is answered by Go.
//
//   npm run dev    → Next dev server on :20127, API proxied to Go (GO_API_URL)
//   npm run build  → static export in out/, copied into the Go embed folder

const GO_API_URL = process.env.GO_API_URL || "http://127.0.0.1:20128";

// The part of CHANGELOG.md about this version, for the screen after an update. It
// is built in, so it shows without internet and always fits the version.
function whatsNew() {
  const read = (path) => readFileSync(new URL(path, import.meta.url), "utf8");
  const version = JSON.parse(read("./package.json")).version.replace(/-.*/, "");
  return read("../CHANGELOG.md").split(/^(?=# v)/m).find((part) => part.startsWith(`# v${version} `)) || "";
}

export default function config(phase) {
  const dev = phase === PHASE_DEVELOPMENT_SERVER;

  /** @type {import('next').NextConfig} */
  const nextConfig = {
    trailingSlash: true,
    env: { WHATS_NEW: whatsNew() },
    images: { unoptimized: true },
    experimental: {
      optimizePackageImports: ["@xyflow/react", "@dnd-kit/core", "@dnd-kit/sortable", "marked"],
    },
    webpack: (config, { isServer }) => {
      if (!isServer) {
        config.resolve.fallback = { ...config.resolve.fallback, fs: false, path: false };
      }
      return config;
    },
  };

  if (dev) {
    // 127.0.0.1 has its own cookies, apart from a router open on localhost.
    nextConfig.allowedDevOrigins = ["127.0.0.1"];
    nextConfig.agentRules = false;
    // Same origin for the browser, so the auth_token cookie set by Go works.
    const toGo = (p) => ({ source: `${p}/:path*`, destination: `${GO_API_URL}${p}/:path*` });
    nextConfig.rewrites = async () => ({
      beforeFiles: [
        toGo("/api"), toGo("/v1"), toGo("/v1beta"), toGo("/oauth"), toGo("/skills"),
      ],
    });
  } else {
    nextConfig.output = "export";
  }
  return nextConfig;
}
