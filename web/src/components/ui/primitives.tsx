import * as React from "react";
import { createPortal } from "react-dom";
import { X } from "lucide-react";
import { AtlasLogo } from "@/components/AtlasLogo";
import { cn } from "@/lib/utils";

export function Card({ className, ...props }: React.HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      className={cn(
        "rounded-2xl border border-white/[0.07] bg-zinc-900/55 text-zinc-100 backdrop-blur-md transition-colors duration-200",
        className
      )}
      {...props}
    />
  );
}

export function CardHeader({ className, ...props }: React.HTMLAttributes<HTMLDivElement>) {
  return <div className={cn("flex flex-col space-y-1 p-5", className)} {...props} />;
}

export function CardTitle({ className, ...props }: React.HTMLAttributes<HTMLHeadingElement>) {
  return <h3 className={cn("text-sm font-semibold tracking-tight text-zinc-100", className)} {...props} />;
}

export function CardContent({ className, ...props }: React.HTMLAttributes<HTMLDivElement>) {
  return <div className={cn("p-5 pt-0", className)} {...props} />;
}

export const Input = React.forwardRef<HTMLInputElement, React.InputHTMLAttributes<HTMLInputElement>>(
  ({ className, ...props }, ref) => (
    <input
      ref={ref}
      className={cn(
        "flex h-10 w-full rounded-xl border border-white/10 bg-zinc-950/75 px-3.5 py-2 text-sm text-zinc-100 placeholder:text-zinc-500 transition-colors focus:border-sky-500/60 focus:outline-none focus:ring-2 focus:ring-sky-500/20 disabled:opacity-50",
        className
      )}
      {...props}
    />
  )
);
Input.displayName = "Input";

export function StatusDot({
  tone = "neutral",
  label,
  pulse = false,
  className,
}: {
  tone?: "online" | "warning" | "danger" | "neutral";
  label?: string;
  pulse?: boolean;
  className?: string;
}) {
  const dotColors = {
    online: "bg-emerald-400",
    warning: "bg-amber-400",
    danger: "bg-red-400",
    neutral: "bg-zinc-500",
  };
  const textColors = {
    online: "text-emerald-400",
    warning: "text-amber-400",
    danger: "text-red-400",
    neutral: "text-zinc-400",
  };

  return (
    <span className={cn("inline-flex items-center gap-1.5 text-xs font-medium", textColors[tone], className)}>
      <span className="relative flex h-2 w-2">
        {pulse && (
          <span
            className={cn(
              "absolute inline-flex h-full w-full animate-ping rounded-full opacity-60",
              dotColors[tone]
            )}
          />
        )}
        <span className={cn("relative inline-flex h-2 w-2 rounded-full", dotColors[tone])} />
      </span>
      {label}
    </span>
  );
}

export function Badge({
  className,
  variant = "default",
  children,
  ...props
}: React.HTMLAttributes<HTMLSpanElement> & {
  variant?: "default" | "success" | "warning" | "danger" | "secondary";
}) {
  const styles = {
    default: "bg-white/[0.06] text-zinc-300",
    success: "bg-emerald-500/12 text-emerald-400",
    warning: "bg-amber-500/12 text-amber-400",
    danger: "bg-red-500/12 text-red-400",
    secondary: "bg-sky-500/12 text-sky-400",
  };
  return (
    <span
      className={cn(
        "inline-flex items-center gap-1 rounded-md px-2 py-0.5 text-[11px] font-medium",
        styles[variant],
        className
      )}
      {...props}
    >
      {children}
    </span>
  );
}

export function PageLoader({
  label = "در حال بارگذاری...",
  fullScreen = false,
}: {
  label?: string;
  fullScreen?: boolean;
}) {
  return (
    <div
      className={cn(
        "flex flex-col items-center justify-center gap-4 text-zinc-400 animate-fade-in",
        fullScreen ? "min-h-screen" : "py-24"
      )}
    >
      <div className="relative flex h-16 w-16 items-center justify-center">
        <span
          className="absolute inset-0 rounded-full border-2 border-transparent border-t-sky-400 border-r-cyan-400/40"
          style={{ animation: "spinSlow 1s linear infinite" }}
        />
        <span className="absolute inset-1.5 rounded-full border border-white/[0.06]" />
        <AtlasLogo size={34} />
      </div>
      <span className="text-xs tracking-wide text-zinc-400">{label}</span>
    </div>
  );
}

export function Modal({
  open,
  onClose,
  title,
  children,
}: {
  open: boolean;
  onClose: () => void;
  title: string;
  children: React.ReactNode;
}) {
  React.useEffect(() => {
    if (!open) return;
    const prevOverflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => {
      document.body.style.overflow = prevOverflow;
      window.removeEventListener("keydown", onKey);
    };
  }, [open, onClose]);

  if (!open) return null;

  return createPortal(
    <div
      className="fixed inset-0 z-[90] flex items-center justify-center bg-black/75 p-4 backdrop-blur-sm"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="animate-modal w-full max-w-lg rounded-2xl border border-white/10 bg-[#111114] p-6 shadow-2xl max-h-[88vh] overflow-y-auto">
        <div className="mb-5 flex items-center justify-between border-b border-white/[0.07] pb-3.5">
          <h3 className="text-base font-bold text-zinc-100">{title}</h3>
          <button
            type="button"
            onClick={onClose}
            className="flex h-8 w-8 items-center justify-center rounded-lg text-zinc-400 transition-colors hover:bg-white/[0.08] hover:text-white cursor-pointer"
            aria-label="بستن"
          >
            <X className="h-4 w-4" />
          </button>
        </div>
        {children}
      </div>
    </div>,
    document.body
  );
}
