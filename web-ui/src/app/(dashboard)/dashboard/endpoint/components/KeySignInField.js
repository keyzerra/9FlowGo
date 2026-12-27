"use client";

import PropTypes from "prop-types";
import { Toggle } from "@/shared/components";
import EditorRow from "./EditorRow";

// 9FlowGo only: whether the holder may sign in to the portal with this key.
export default function KeySignInField({ checked, onChange }) {
  return (
    <EditorRow
      icon="login"
      label="Sign-in"
      hint="The holder can sign in to see this key's usage, limits and models. Turn it on in Settings too."
      control={<Toggle checked={checked} onChange={onChange} title="Allow sign-in with this key" />}
    />
  );
}

KeySignInField.propTypes = { checked: PropTypes.bool.isRequired, onChange: PropTypes.func.isRequired };
