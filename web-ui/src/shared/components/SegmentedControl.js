"use client";

import { cn } from "@/shared/utils/cn";

const sizes = {
  sm: "kz-segment-sm",
  md: "",
  lg: "kz-segment-lg",
};

export default function SegmentedControl({
  options = [],
  value,
  onChange,
  size = "md",
  ariaLabel = "View",
  className,
}) {
  return (
    <div role="group" aria-label={ariaLabel} className={cn("kz-segment", sizes[size], className)}>
      {options.map((option) => (
        <button
          key={option.value}
          type="button"
          onClick={() => onChange(option.value)}
          aria-pressed={value === option.value}
        >
          {option.icon && (
            <span className="material-symbols-outlined text-[16px]" aria-hidden="true">{option.icon}</span>
          )}
          {option.label}
        </button>
      ))}
    </div>
  );
}
