"use client";

import { useEffect, useRef } from "react";
import { cn } from "@/shared/utils/cn";
import Button from "./Button";

// Open dialogs, topmost last. Only that one answers Escape and Tab, so closing a
// picker never takes the form behind it along.
const openDialogs = [];

// Shared dialog behavior: Escape, focus trap/restore and scroll lock.
export function useDialogBehavior({ isOpen, onClose, panelRef }) {
  const onCloseRef = useRef(onClose);

  useEffect(() => {
    onCloseRef.current = onClose;
  }, [onClose]);

  useEffect(() => {
    if (!isOpen) return;
    const panel = panelRef.current;
    // The one below gives up its veil, so that two do not add up.
    const below = openDialogs[openDialogs.length - 1]?.current;
    if (below) below.dataset.under = "true";
    openDialogs.push(panelRef);
    const previouslyFocused = document.activeElement;
    const wasLocked = document.documentElement.classList.contains("lg-scroll-locked");
    const bodyOverflow = document.body.style.overflow;
    const scrollRegion = document.querySelector(".lg-scroll-region");
    const regionOverflow = scrollRegion?.style.overflow;

    document.body.style.overflow = "hidden";
    document.documentElement.classList.add("lg-scroll-locked");
    if (scrollRegion) scrollRegion.style.overflow = "hidden";

    const selector = 'a[href], button:not([disabled]), textarea:not([disabled]), input:not([disabled]), select:not([disabled]), [tabindex]:not([tabindex="-1"])';
    const getFocusable = () => Array.from(panel?.querySelectorAll(selector) || [])
      .filter((el) => el.getClientRects().length > 0);

    const focusFirst = () => {
      // A dialog can name its field; on touch that would only raise the keyboard.
      const preferred = window.matchMedia("(pointer: fine)").matches && panel?.querySelector("[data-autofocus]");
      const first = preferred || getFocusable()[0];
      if (first) first.focus();
      else panel?.focus();
    };
    const timer = window.setTimeout(focusFirst, 0);

    const handleKeyDown = (event) => {
      // A nested picker/confirmation owns Escape and Tab until it closes.
      if (panel?.inert || openDialogs[openDialogs.length - 1] !== panelRef) return;
      // So does an open select: Escape closes its list, not the dialog.
      if (event.target instanceof Element && event.target.closest("option")) return;
      if (event.key === "Escape") {
        event.preventDefault();
        onCloseRef.current?.();
        return;
      }
      if (event.key !== "Tab") return;

      const items = getFocusable();
      if (!items.length) {
        event.preventDefault();
        panel?.focus();
        return;
      }
      const first = items[0];
      const last = items[items.length - 1];
      if (!panel?.contains(document.activeElement)) {
        event.preventDefault();
        first.focus();
      } else if (event.shiftKey && (document.activeElement === first || document.activeElement === panel)) {
        event.preventDefault();
        last.focus();
      } else if (!event.shiftKey && document.activeElement === last) {
        event.preventDefault();
        first.focus();
      }
    };

    document.addEventListener("keydown", handleKeyDown);
    return () => {
      window.clearTimeout(timer);
      openDialogs.splice(openDialogs.indexOf(panelRef), 1);
      delete openDialogs[openDialogs.length - 1]?.current?.dataset.under;
      document.removeEventListener("keydown", handleKeyDown);
      document.body.style.overflow = bodyOverflow;
      if (!wasLocked) document.documentElement.classList.remove("lg-scroll-locked");
      if (scrollRegion) scrollRegion.style.overflow = regionOverflow || "";
      if (previouslyFocused instanceof HTMLElement) previouslyFocused.focus();
    };
  }, [isOpen, panelRef]);
}

export default function Modal({
  isOpen,
  onClose,
  title,
  children,
  footer,
  size = "md",
  closeOnOverlay = true,
  showTrafficLights = true,
  inert = false,
  className,
}) {
  const panelRef = useRef(null);
  const sizes = {
    sm: "max-w-sm",
    md: "max-w-md",
    lg: "max-w-lg",
    xl: "max-w-xl",
    full: "max-w-4xl",
  };

  useDialogBehavior({ isOpen, onClose, panelRef });

  if (!isOpen) return null;

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center p-4">
      {/* Overlay */}
      <div
        className="absolute inset-0 lg-scrim fade-in"
        onClick={closeOnOverlay ? onClose : undefined}
      />

      {/* Modal content */}
      <div
        ref={panelRef}
        role="dialog"
        inert={inert}
        aria-modal="true"
        aria-label={title || "Dialog"}
        tabIndex={-1}
        className={cn(
          "kz-dialog relative flex w-full flex-col",
          "lg-materialize",
          sizes[size],
          className
        )}
      >
        {/* Header */}
        {(title || showTrafficLights) && (
          <div className="kz-dialog-head">
            {title ? (
              <h2 className="min-w-0 truncate text-[15px] font-medium tracking-[-0.01em] text-text-main">{title}</h2>
            ) : (
              <span />
            )}
            <button type="button" onClick={onClose} aria-label="Close" className="kz-dialog-close">
              <span className="material-symbols-outlined text-[18px]" aria-hidden="true">close</span>
            </button>
          </div>
        )}

        {/* Body */}
        <div className="kz-dialog-body custom-scrollbar">{children}</div>

        {/* Footer */}
        {footer && <div className="kz-dialog-foot">{footer}</div>}
      </div>
    </div>
  );
}

export function ConfirmModal({
  isOpen,
  onClose,
  onConfirm,
  title = "Confirm",
  message,
  confirmText = "Confirm",
  cancelText = "Cancel",
  variant = "danger",
  loading = false,
}) {
  return (
    <Modal
      isOpen={isOpen}
      onClose={onClose}
      title={title}
      size="sm"
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={loading}>
            {cancelText}
          </Button>
          <Button variant={variant} onClick={onConfirm} loading={loading}>
            {confirmText}
          </Button>
        </>
      }
    >
      <p className="text-sm leading-relaxed text-text-muted">{message}</p>
    </Modal>
  );
}
