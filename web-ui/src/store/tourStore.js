"use client";

import { create } from "zustand";

// The tour of the dashboard: started by itself on a new installation, or from
// the menu at the top right.
const useTourStore = create((set) => ({
  open: false,
  start: () => set({ open: true }),
  stop: () => set({ open: false }),
}));

export default useTourStore;
