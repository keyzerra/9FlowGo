"use client";

import { cn } from "@/shared/utils/cn";

// Keyzerra tag: plain label text led by a small tone dot, no pill container.
const tones = {
  default: "kz-tag-neutral",
  neutral: "kz-tag-neutral",
  primary: "kz-tag-primary",
  success: "kz-tag-success",
  warning: "kz-tag-warning",
  error: "kz-tag-error",
  info: "kz-tag-info",
};

const sizes = {
  sm: "text-[10px]",
  md: "text-[11px]",
  lg: "text-xs",
};

export default function Badge({
  children,
  variant = "default",
  size = "md",
  // eslint-disable-next-line no-unused-vars
  dot = false,
  icon,
  className,
}) {
  return (
    <span className={cn("kz-tag", tones[variant] || tones.default, sizes[size], icon && "kz-tag-icon", className)}>
      {icon && <span className="material-symbols-outlined text-[13px]" aria-hidden="true">{icon}</span>}
      {children}
    </span>
  );
}
