"use client";

import { useState, useEffect, useRef } from "react";
import PropTypes from "prop-types";
import ChangelogModal from "./ChangelogModal";
import { ConfirmModal } from "./Modal";
import KeyzerraMark from "./KeyzerraMark";
import { APP_CONFIG } from "@/shared/constants/config";
import useFarewellStore from "@/store/farewellStore";
import useTourStore from "@/store/tourStore";

function MenuItem({ icon, label, hint, onClick, trailing, danger }) {
  return (
    <button
      type="button"
      role="menuitem"
      onClick={onClick}
      className={`kz-menu-item ${danger ? "is-danger" : ""}`}
    >
      <span aria-hidden="true" className="kz-menu-icon material-symbols-outlined">{icon}</span>
      <span className="flex min-w-0 flex-1 flex-col text-left">
        <span className="truncate">{label}</span>
        {hint && <span className="kz-menu-hint">{hint}</span>}
      </span>
      {trailing && <span className="text-base">{trailing}</span>}
    </button>
  );
}

MenuItem.propTypes = {
  icon: PropTypes.string.isRequired,
  label: PropTypes.string.isRequired,
  hint: PropTypes.string,
  onClick: PropTypes.func.isRequired,
  trailing: PropTypes.node,
  danger: PropTypes.bool,
};

export default function HeaderMenu() {
  const [isOpen, setIsOpen] = useState(false);
  const [changelogOpen, setChangelogOpen] = useState(false);
  const [shutdownOpen, setShutdownOpen] = useState(false);
  const menuRef = useRef(null);
  const menuPanelRef = useRef(null);
  const triggerRef = useRef(null);

  const logout = useFarewellStore((s) => s.logout);
  const shutdown = useFarewellStore((s) => s.shutdown);

  useEffect(() => {
    const handleClickOutside = (e) => {
      if (menuRef.current && !menuRef.current.contains(e.target)) {
        setIsOpen(false);
      }
    };
    if (!isOpen) return;
    document.addEventListener("mousedown", handleClickOutside);
    const frame = requestAnimationFrame(() => {
      menuPanelRef.current?.querySelector('[role="menuitem"]')?.focus();
    });
    const handleEscape = (event) => {
      if (event.key !== "Escape") return;
      event.preventDefault();
      setIsOpen(false);
      triggerRef.current?.focus();
    };
    document.addEventListener("keydown", handleEscape);
    return () => {
      cancelAnimationFrame(frame);
      document.removeEventListener("mousedown", handleClickOutside);
      document.removeEventListener("keydown", handleEscape);
    };
  }, [isOpen]);

  const close = () => setIsOpen(false);

  const handleMenuKeyDown = (event) => {
    const items = Array.from(menuPanelRef.current?.querySelectorAll('[role="menuitem"]') || []);
    const index = items.indexOf(document.activeElement);
    if (event.key === "ArrowDown") {
      event.preventDefault();
      items[(index + 1) % items.length]?.focus();
    } else if (event.key === "ArrowUp") {
      event.preventDefault();
      items[(index - 1 + items.length) % items.length]?.focus();
    } else if (event.key === "Home") {
      event.preventDefault();
      items[0]?.focus();
    } else if (event.key === "End") {
      event.preventDefault();
      items[items.length - 1]?.focus();
    } else if (event.key === "Tab") {
      setIsOpen(false);
    }
  };

  return (
    <>
      <div className="relative" ref={menuRef}>
        <button
          ref={triggerRef}
          type="button"
          onClick={() => setIsOpen((v) => !v)}
          className="kz-icon-btn"
          title="Menu"
          aria-label={isOpen ? "Close menu" : "Open menu"}
          aria-haspopup="menu"
          aria-expanded={isOpen}
          aria-controls="app-menu"
        >
          <span aria-hidden="true" className="material-symbols-outlined" style={{ fontSize: "18px" }}>grid_view</span>
        </button>

        {isOpen && (
          <div
            ref={menuPanelRef}
            id="app-menu"
            className="kz-menu absolute right-0 top-full mt-2 w-64 z-50 lg-materialize origin-top-right"
            role="menu"
            aria-label="App menu"
            onKeyDown={handleMenuKeyDown}
          >
            <div className="kz-menu-head">
              <KeyzerraMark className="h-5 w-auto text-text-main" />
              <span className="min-w-0 flex-1 truncate text-[13px] font-medium text-text-main">{APP_CONFIG.name}</span>
              <span className="kz-chip">v{APP_CONFIG.version}</span>
            </div>
            <div className="kz-menu-group">
              <MenuItem
                icon="history"
                label="Change Log"
                hint="What's new in each release"
                onClick={() => { close(); setChangelogOpen(true); }}
              />
              <MenuItem
                icon="explore"
                label="Take the tour"
                hint="What 9FlowGo does, in a minute"
                onClick={() => { close(); useTourStore.getState().start(); }}
              />
            </div>
            <div className="kz-menu-group kz-menu-group-rule">
              <p className="kz-menu-label">Session</p>
              <MenuItem
                icon="logout"
                label="Logout"
                onClick={() => { close(); logout(); }}
              />
              <MenuItem
                icon="power_settings_new"
                label="Shutdown"
                hint="Stop the router process"
                danger
                onClick={() => { close(); setShutdownOpen(true); }}
              />
            </div>
          </div>
        )}
      </div>

      <ChangelogModal isOpen={changelogOpen} onClose={() => setChangelogOpen(false)} />
      <ConfirmModal
        isOpen={shutdownOpen}
        onClose={() => setShutdownOpen(false)}
        onConfirm={() => { setShutdownOpen(false); shutdown(); }}
        title="Close Proxy"
        message="Are you sure you want to close the proxy server?"
        confirmText="Close"
        cancelText="Cancel"
        variant="danger"
      />
    </>
  );
}
