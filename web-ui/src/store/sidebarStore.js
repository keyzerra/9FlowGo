"use client";

import { create } from "zustand";

// Whether the desktop sidebar is collapsed to a rail of icons. The class on <html>
// does the styling; the script in the root layout sets it before the first paint.
const KEY = "sidebar";
const RAIL_CLASS = "kz-rail";

const useSidebarStore = create((set) => ({
  rail: false,
  init: () => set({ rail: document.documentElement.classList.contains(RAIL_CLASS) }),
  setRail: (rail) => {
    document.documentElement.classList.toggle(RAIL_CLASS, rail);
    try { localStorage.setItem(KEY, rail ? "rail" : "full"); } catch { /* storage blocked */ }
    set({ rail });
  },
}));

export default useSidebarStore;
