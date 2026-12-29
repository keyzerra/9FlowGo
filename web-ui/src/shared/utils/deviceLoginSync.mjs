// Pure rules for cross-tab device-code login coordination. Kept in a plain
// .mjs module so node:test can check them without compiling JSX.

export const DEVICE_LOGIN_CHANNEL = "oauth_device_login";

// Whether a BroadcastChannel notice from another browsing context should
// retire this tab's device-code poll. A notice is ignored when it belongs to
// another provider, is older than the poll it would affect, or when nothing
// is polling here. BroadcastChannel never delivers to its own sender.
export function shouldApplyDeviceMessage(msg, provider, poll) {
  if (!msg || msg.provider !== provider) return false;
  if (msg.type !== "start" && msg.type !== "success") return false;
  if (!poll || !poll.deviceCode) return false;
  if (typeof msg.sentAt === "number" && msg.sentAt < poll.startedAt) return false;
  return true;
}
