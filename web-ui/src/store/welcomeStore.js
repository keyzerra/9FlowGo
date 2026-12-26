"use client";

import { create } from "zustand";

// Whether the full-screen welcome after a sign-in is showing. It sits in the root
// layout, so it stays up while the dashboard replaces the login page behind it.
const useWelcomeStore = create((set) => ({
  open: false,
  show: () => set({ open: true }),
  hide: () => set({ open: false }),
}));

export default useWelcomeStore;
