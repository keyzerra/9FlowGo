"use client";

import Link from "next/link";
import { cn } from "@/shared/utils/cn";

const variants = {
  primary: "bg-primary hover:bg-primary-hover text-on-primary",
  secondary: "bg-brand-600/[0.04] hover:bg-brand-600/[0.09] dark:bg-white/[0.05] dark:hover:bg-white/10 border border-border text-text-main disabled:opacity-50",
  outline: "bg-transparent border border-border text-text-main hover:bg-black/[0.03] dark:hover:bg-white/[0.05]",
  ghost: "text-text-muted hover:bg-black/[0.04] dark:hover:bg-white/[0.06] hover:text-text-main",
  danger: "lg-btn-danger",
  success: "lg-btn-success",
};

const sizes = {
  xs: "h-6 px-2.5 text-[11px] rounded-full gap-1.5",
  sm: "h-7 px-3 text-xs rounded-full",
  md: "h-9 px-4 text-sm rounded-full",
  lg: "h-11 px-6 text-sm rounded-full",
};

// With href it is a link that looks the same: a page of the dashboard, or an
// outside address in a new tab.
export default function Button({
  children,
  variant = "primary",
  size = "md",
  type = "button",
  icon,
  iconRight,
  disabled = false,
  loading = false,
  fullWidth = false,
  className,
  href,
  ...props
}) {
  const Tag = !href ? "button" : href.startsWith("/") ? Link : "a";
  const own = !href ? { type, disabled: disabled || loading }
    : { href, ...(Tag === "a" ? { target: "_blank", rel: "noopener noreferrer" } : {}) };
  return (
    <Tag
      {...own}
      className={cn(
        "lg-btn inline-flex items-center justify-center gap-2 font-semibold cursor-pointer whitespace-nowrap",
        "transition-all duration-150 ease-out",
        "active:scale-[0.97] disabled:opacity-50 disabled:cursor-not-allowed disabled:active:scale-100",
        variants[variant],
        sizes[size],
        fullWidth && "w-full",
        className
      )}
      {...props}
    >
      {loading ? (
        <span aria-hidden="true" className={cn("material-symbols-outlined animate-spin", size === "xs" ? "text-[14px]" : "text-[18px]")}>progress_activity</span>
      ) : icon ? (
        <span aria-hidden="true" className={cn("material-symbols-outlined", size === "xs" ? "text-[14px]" : "text-[18px]")}>{icon}</span>
      ) : null}
      {children}
      {iconRight && !loading && (
        <span aria-hidden="true" className={cn("material-symbols-outlined", size === "xs" ? "text-[14px]" : "text-[18px]")}>{iconRight}</span>
      )}
    </Tag>
  );
}
