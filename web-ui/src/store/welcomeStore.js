"use client";

import { create } from "zustand";

// The full-screen welcomes. They sit in the root layout, so they stay up while
// the dashboard replaces the login page behind them.
//   open  after a sign-in
//   news  after an update: what is new in this version. It waits for the other.
const useWelcomeStore = create((set) => ({
  open: false,
  leaving: false, // sliding away
  greeted: false, // the sign-in welcome was shown
  news: false,
  from: null, // where the logo and the word stood: the news start from there
  show: () => set({ open: true, leaving: false, greeted: true }),
  leave: () => set({ leaving: true }),
  hide: () => set({ open: false, leaving: false }),
  handOver: (from) => set({ open: false, leaving: false, from }),
  showNews: () => set({ news: true }),
  hideNews: () => set({ news: false, from: null }),
}));

export default useWelcomeStore;
