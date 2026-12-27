import { create } from "zustand";

// Names the page in the header when its address does not: a custom provider's
// name is only known to the page that loaded it. { id, name, image } | null
export const useHeaderTitleStore = create((set) => ({
  page: null,
  show: (page) => set({ page }),
  clear: () => set({ page: null }),
}));
