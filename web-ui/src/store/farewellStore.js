"use client";

import { create } from "zustand";

// The full-screen goodbye: "logout", "shutdown", or "" while it is not showing.
// Like the welcome it sits in the root layout, above the page change.
const useFarewellStore = create((set) => ({
  kind: "",
  logout: () => set({ kind: "logout" }),
  shutdown: () => set({ kind: "shutdown" }),
  hide: () => set({ kind: "" }),
}));

export default useFarewellStore;
