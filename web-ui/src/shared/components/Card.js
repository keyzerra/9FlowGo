"use client";

import { cn } from "@/shared/utils/cn";

export default function Card({
  children,
  title,
  subtitle,
  icon,
  action,
  padding = "md",
  hover = false,
  elev = false,
  className,
  style,
  ...props
}) {
  const paddings = {
    none: "",
    xs: "p-3",
    sm: "p-4",
    md: "p-6",
    lg: "p-8",
  };
  const padUnits = { none: 0, xs: 3, sm: 4, md: 6, lg: 8 };
  // The box padding, so a heading row can bleed into a Keyzerra header bar
  // (globals.css .kz-box). A p-N in className wins over the padding prop.
  const own = typeof className === "string" ? className.match(/(?:^|\s)p-(\d+(?:\.5)?)(?=\s|$)/) : null;
  const pad = own ? Number(own[1]) : padUnits[padding] ?? 6;

  return (
    <div
      style={{ "--box-pad": `${pad * 0.25}rem`, ...style }}
      className={cn(
        "lg-surface kz-box rounded-[14px]",
        elev && "lg-elevated",
        hover && "lg-interactive cursor-pointer",
        paddings[padding],
        className
      )}
      {...props}
    >
      {(title || action) && (
        <div className="kz-box-head flex items-center justify-between">
          <div className="flex items-center gap-3">
            {icon && (
              <span className="material-symbols-outlined text-[18px] text-text-muted">{icon}</span>
            )}
            <div>
              {title && (
                <h3 className="text-text-main font-semibold">{title}</h3>
              )}
              {subtitle && (
                <p className="text-sm text-text-muted">{subtitle}</p>
              )}
            </div>
          </div>
          {action}
        </div>
      )}
      {children}
    </div>
  );
}

Card.Section = function CardSection({ children, className, ...props }) {
  return (
    <div
      className={cn(
        "p-4 rounded-[14px] lg-inset",
        className
      )}
      {...props}
    >
      {children}
    </div>
  );
};

Card.Row = function CardRow({ children, className, ...props }) {
  return (
    <div
      className={cn(
        "p-3 -mx-3 px-3 transition-colors",
        "border-b border-border-subtle last:border-b-0",
        "hover:bg-[rgb(var(--brand-rgb)/0.03)] rounded-[10px]",
        className
      )}
      {...props}
    >
      {children}
    </div>
  );
};

Card.ListItem = function CardListItem({
  children,
  actions,
  className,
  ...props
}) {
  return (
    <div
      className={cn(
        "group flex items-center justify-between p-3 -mx-3 px-3",
        "border-b border-border-subtle last:border-b-0",
        "hover:bg-[rgb(var(--brand-rgb)/0.03)] transition-colors rounded-[10px]",
        className
      )}
      {...props}
    >
      <div className="flex-1 min-w-0">{children}</div>
      {actions && (
        <div className="flex items-center gap-1 opacity-100 sm:opacity-0 sm:group-hover:opacity-100 sm:group-focus-within:opacity-100 transition-opacity">
          {actions}
        </div>
      )}
    </div>
  );
};
