"use client";

import { useCallback, useRef } from "react";

// Lets a plain mouse wheel move a strip that scrolls sideways. Returns a ref
// for the strip; at either end the wheel scrolls the page again.
export function useWheelScroll() {
  const cleanup = useRef(null);
  return useCallback((el) => {
    cleanup.current?.();
    cleanup.current = null;
    if (!el) return;
    const onWheel = (event) => {
      if (event.ctrlKey || Math.abs(event.deltaX) > Math.abs(event.deltaY)) return;
      const max = el.scrollWidth - el.clientWidth;
      if (max <= 1) return; // stacked layout, or everything fits
      const next = Math.min(max, Math.max(0, el.scrollLeft + event.deltaY));
      if (Math.abs(next - el.scrollLeft) < 1) return;
      event.preventDefault();
      el.scrollLeft = next;
    };
    el.addEventListener("wheel", onWheel, { passive: false });
    cleanup.current = () => el.removeEventListener("wheel", onWheel);
  }, []);
}
