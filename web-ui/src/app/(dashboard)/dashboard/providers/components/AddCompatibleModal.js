"use client";

import PropTypes from "prop-types";
import CompatibleNodeModal from "./CompatibleNodeModal";

const TITLES = { openai: "Add OpenAI Compatible", anthropic: "Add Anthropic Compatible" };

export default function AddCompatibleModal({ variant, isOpen, onClose, onCreated }) {
  const create = async (fields) => {
    const res = await fetch("/api/provider-nodes", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(fields),
    });
    const data = await res.json();
    if (!res.ok) return data.error || "Failed to create provider";
    onCreated(data.node);
    return "";
  };

  return (
    <CompatibleNodeModal
      variant={variant}
      title={TITLES[variant]}
      isOpen={isOpen}
      onClose={onClose}
      onSubmit={create}
      submitLabel="Create"
      busyLabel="Creating..."
    />
  );
}

AddCompatibleModal.propTypes = {
  variant: PropTypes.oneOf(["openai", "anthropic"]).isRequired,
  isOpen: PropTypes.bool.isRequired,
  onClose: PropTypes.func.isRequired,
  onCreated: PropTypes.func.isRequired,
};
