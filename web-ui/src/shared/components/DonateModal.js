"use client";

import { useRef } from "react";
import { createPortal } from "react-dom";
import PropTypes from "prop-types";
import { useDialogBehavior } from "./Modal";
import { APP_CONFIG, DONATE_CONFIG } from "@/shared/constants/config";
import { DONATE_QR } from "@/shared/constants/donateQr";
import { useCopyToClipboard } from "@/shared/hooks/useCopyToClipboard";

export default function DonateModal({ isOpen, onClose }) {
  const panelRef = useRef(null);
  const { copied, copy } = useCopyToClipboard();
  useDialogBehavior({ isOpen, onClose, panelRef });

  if (!isOpen || typeof document === "undefined") return null;

  const address = DONATE_CONFIG.url.replace("https://", "");
  return createPortal(
    <div className="fixed inset-0 z-50 flex items-center justify-center p-4">
      <div className="absolute inset-0 lg-scrim fade-in" onClick={onClose} />
      <div
        ref={panelRef}
        role="dialog"
        aria-modal="true"
        aria-label={`Support ${APP_CONFIG.name}`}
        tabIndex={-1}
        className="kz-dialog kz-donate relative lg-materialize"
      >
        <div className="kz-dialog-head">
          <h2>
            <span className="material-symbols-outlined" aria-hidden="true">volunteer_activism</span>
            <span>Support 9FlowGo</span>
          </h2>
          <button type="button" onClick={onClose} className="kz-dialog-close" aria-label="Close">
            <span className="material-symbols-outlined text-[20px]" aria-hidden="true">close</span>
          </button>
        </div>
        <div className="kz-donate-body">
          {/* Always dark on light, in both themes, so that a camera can read it. */}
          <svg className="kz-donate-qr" viewBox={`-3 -3 ${DONATE_QR.size + 6} ${DONATE_QR.size + 6}`} role="img" aria-label={`QR code: ${address}`} shapeRendering="crispEdges">
            <path d={DONATE_QR.path} />
          </svg>
          <div>
            <p>If 9FlowGo helps your work, you can support its development through Saweria. Thank you!</p>
            <a href={DONATE_CONFIG.url} target="_blank" rel="noopener noreferrer" className="kz-donate-open">
              <span>Open Saweria</span>
              <span className="material-symbols-outlined" aria-hidden="true">open_in_new</span>
            </a>
            <button type="button" className="kz-donate-copy" onClick={() => copy(DONATE_CONFIG.url)} aria-label="Copy link" title="Copy link">
              <span data-i18n-skip="true">{address}</span>
              <span className="material-symbols-outlined" aria-hidden="true">{copied ? "check" : "content_copy"}</span>
            </button>
          </div>
        </div>
      </div>
    </div>,
    document.body
  );
}

DonateModal.propTypes = {
  isOpen: PropTypes.bool.isRequired,
  onClose: PropTypes.func.isRequired,
};
