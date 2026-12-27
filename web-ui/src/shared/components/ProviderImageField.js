"use client";

import { useRef, useState } from "react";
import PropTypes from "prop-types";
import Button from "./Button";

const SIDE = 128; // px: twice the largest size a provider logo is shown in
const DEFAULT = "/favicon.svg"; // what the server answers for a provider without a picture

// Fits any picture the browser can read into a square PNG, see-through where it
// does not fill it.
async function toPng(file) {
  const url = URL.createObjectURL(file);
  try {
    const img = new Image();
    img.src = url;
    await img.decode();
    const w = img.naturalWidth || SIDE;
    const h = img.naturalHeight || SIDE;
    const scale = SIDE / Math.max(w, h);
    const canvas = document.createElement("canvas");
    canvas.width = SIDE;
    canvas.height = SIDE;
    const g = canvas.getContext("2d");
    g.imageSmoothingQuality = "high";
    g.drawImage(img, (SIDE - w * scale) / 2, (SIDE - h * scale) / 2, w * scale, h * scale);
    return canvas.toDataURL("image/png");
  } finally {
    URL.revokeObjectURL(url);
  }
}

/**
 * The picture of a custom provider. value: a data URL once one was chosen, "" to
 * remove it, undefined while unchanged; current is the address of the saved one.
 */
export default function ProviderImageField({ value, current, onChange }) {
  const fileRef = useRef(null);
  const [error, setError] = useState("");
  const shown = value ?? current ?? "";

  const choose = async (file) => {
    if (!file) return;
    setError("");
    try {
      onChange(await toPng(file));
    } catch {
      setError("This file could not be read as a picture.");
    }
  };

  return (
    <div className="kz-image-field" onDragOver={(e) => e.preventDefault()} onDrop={(e) => { e.preventDefault(); choose(e.dataTransfer.files[0]); }}>
      {/* eslint-disable-next-line @next/next/no-img-element */}
      <img src={shown || DEFAULT} alt="" width={56} height={56} />
      <div>
        <span>Picture</span>
        <p role="status" className={error ? "is-bad" : ""}>{error || (shown ? "Shown wherever this provider appears." : "Optional. Without one, the 9FlowGo logo is used.")}</p>
      </div>
      <input ref={fileRef} type="file" accept="image/*" hidden onChange={(e) => { choose(e.target.files[0]); e.target.value = ""; }} />
      <div className="kz-image-tools">
        <Button size="sm" variant="secondary" icon="image" onClick={() => fileRef.current?.click()}>{shown ? "Change" : "Choose"}</Button>
        {shown && <Button size="sm" variant="ghost" onClick={() => { setError(""); onChange(current ? "" : undefined); }}>Remove</Button>}
      </div>
    </div>
  );
}

ProviderImageField.propTypes = { value: PropTypes.string, current: PropTypes.string, onChange: PropTypes.func.isRequired };
