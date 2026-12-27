"use client";

import { useRef } from "react";
import { cn } from "@/shared/utils/cn";
import { useDialogBehavior } from "./Modal";

export default function Drawer({
  isOpen,
  onClose,
  title,
  children,
  width = "md",
  className
}) {
  const panelRef = useRef(null);
  const widths = {
    sm: "w-[400px]",
    md: "w-[500px]",
    lg: "w-[600px]",
    xl: "w-[800px]",
    full: "w-full",
  };

  useDialogBehavior({ isOpen, onClose, panelRef });

  if (!isOpen) return null;

  return (
    <div className="fixed inset-0 z-50">
      {/* Overlay */}
      <div
        className="absolute inset-0 lg-scrim fade-in cursor-pointer"
        onClick={onClose}
        aria-hidden="true"
      />

      {/* Drawer panel */}
      <div
        ref={panelRef}
        role="dialog"
        aria-modal="true"
        aria-label={title || "Panel"}
        tabIndex={-1}
        className={cn(
          "kz-dialog kz-drawer absolute right-0 top-0 h-full flex flex-col",
          "max-w-full slide-in-right",
          widths[width] || widths.md,
          className
        )}
      >
        {/* Header */}
        <div className="kz-dialog-head flex-shrink-0">
          {title ? (
            <h2 className="min-w-0 truncate text-[15px] font-medium tracking-[-0.01em] text-text-main">{title}</h2>
          ) : (
            <span />
          )}
          <button type="button" onClick={onClose} aria-label="Close panel" className="kz-dialog-close">
            <span className="material-symbols-outlined text-[18px]" aria-hidden="true">close</span>
          </button>
        </div>

        {/* Body */}
        <div className="flex-1 overflow-y-auto px-6 pb-6 pt-2 custom-scrollbar">
          {children}
        </div>
      </div>
    </div>
  );
}
