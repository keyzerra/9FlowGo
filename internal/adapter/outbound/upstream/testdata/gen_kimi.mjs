// Generates kimi.json from the original JS (9router/open-sse/services/kimi.js
// and config/appConstants.js). Run: node gen_kimi.mjs > kimi.json
const nativeFetch = globalThis.fetch;
const SRC = "../../../../../../9router/open-sse";
const svc = await import(`${SRC}/services/kimi.js`);
const app = await import(`${SRC}/config/appConstants.js`);
globalThis.fetch = nativeFetch;

const platformKeys = {};
for (const k of ["sk-kimi-abc", "sk-abc", "", "kimi", "sk-kimi-", "SK-KIMI-x"]) {
  platformKeys[k] = svc.isKimiPlatformApiKey(k);
}
process.stdout.write(JSON.stringify({
  codePrefix: svc.KIMI_CODE_API_KEY_PREFIX,
  platformBase: svc.KIMI_PLATFORM_BASE_URL,
  endpoints: svc.KIMI_PLATFORM_ENDPOINTS,
  platformKeys,
  headerKeys: Object.keys(app.buildKimiHeaders("dev-1")).sort(),
  headerPlatform: app.buildKimiHeaders("dev-1")["X-Msh-Platform"],
  headerDeviceId: app.buildKimiHeaders("  dev-1  ")["X-Msh-Device-Id"],
  headerFallbackPrefix: app.buildKimiHeaders("")["X-Msh-Device-Id"].slice(0, 5),
}, null, 1) + "\n");
