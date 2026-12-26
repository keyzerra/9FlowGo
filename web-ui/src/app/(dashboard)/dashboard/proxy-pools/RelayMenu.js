"use client";

import PropTypes from "prop-types";
import { Button } from "@/shared/components";
import ActionMenu from "@/shared/components/ActionMenu";

export const RELAYS = [
  { id: "cloudflare", name: "Cloudflare", icon: "cloud", free: "100,000 requests a day" },
  { id: "vercel", name: "Vercel", icon: "cloud_upload", free: "100 GB a month" },
  { id: "deno", name: "Deno", icon: "terminal", free: "1M requests a month" },
  { id: "netlify", name: "Netlify", icon: "deployed_code", free: "125,000 calls a month" },
];

export default function RelayMenu({ onPick }) {
  return (
    <ActionMenu
      label="Deploy relay"
      className="kz-relay-menu"
      items={RELAYS.map((r) => ({ icon: r.icon, label: r.name, hint: r.free, onSelect: () => onPick(r.id) }))}
      trigger={({ open, ...props }) => (
        <Button variant="secondary" icon="rocket_launch" iconRight={open ? "expand_less" : "expand_more"} {...props}>
          Deploy Relay
        </Button>
      )}
    />
  );
}

RelayMenu.propTypes = { onPick: PropTypes.func.isRequired };
