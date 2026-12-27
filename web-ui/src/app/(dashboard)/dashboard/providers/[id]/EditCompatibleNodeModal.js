"use client";

import PropTypes from "prop-types";
import CompatibleNodeModal from "../components/CompatibleNodeModal";

export default function EditCompatibleNodeModal({ isOpen, node, onSave, onClose, isAnthropic }) {
  if (!node) return null;

  // The kind of provider cannot change, so it is not sent.
  const save = ({ name, prefix, baseUrl, apiType, image }) => onSave({ name, prefix, baseUrl, image, ...(isAnthropic ? {} : { apiType }) });

  return (
    <CompatibleNodeModal
      key={`${node.id}-${isOpen}`} // opens with the saved values
      variant={isAnthropic ? "anthropic" : "openai"}
      title={isAnthropic ? "Edit Anthropic Compatible" : "Edit OpenAI Compatible"}
      node={node}
      isOpen={isOpen}
      onClose={onClose}
      onSubmit={save}
      submitLabel="Save"
      busyLabel="Saving..."
    />
  );
}

EditCompatibleNodeModal.propTypes = {
  isOpen: PropTypes.bool.isRequired,
  node: PropTypes.shape({
    id: PropTypes.string,
    name: PropTypes.string,
    prefix: PropTypes.string,
    apiType: PropTypes.string,
    baseUrl: PropTypes.string,
  }),
  onSave: PropTypes.func.isRequired, // resolves to an error message, if any
  onClose: PropTypes.func.isRequired,
  isAnthropic: PropTypes.bool,
};
