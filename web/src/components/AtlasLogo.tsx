import { cn } from "@/lib/utils";

export function AtlasLogo({
  size = 38,
  className,
}: {
  size?: number;
  className?: string;
}) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 64 64"
      fill="none"
      xmlns="http://www.w3.org/2000/svg"
      className={cn("shrink-0 select-none", className)}
      aria-label="Atlas"
    >
      <defs>
        <linearGradient id="atlasLogoBg" x1="8" y1="6" x2="56" y2="58" gradientUnits="userSpaceOnUse">
          <stop offset="0%" stopColor="#0f172a" />
          <stop offset="100%" stopColor="#09090b" />
        </linearGradient>
        <linearGradient id="atlasLogoStroke" x1="14" y1="14" x2="50" y2="50" gradientUnits="userSpaceOnUse">
          <stop offset="0%" stopColor="#38bdf8" />
          <stop offset="55%" stopColor="#06b6d4" />
          <stop offset="100%" stopColor="#34d399" />
        </linearGradient>
      </defs>
      <rect
        x="2"
        y="2"
        width="60"
        height="60"
        rx="16"
        fill="url(#atlasLogoBg)"
        stroke="url(#atlasLogoStroke)"
        strokeOpacity="0.35"
        strokeWidth="2"
      />
      <path
        d="M18 44L32 16L46 44"
        stroke="url(#atlasLogoStroke)"
        strokeWidth="4.2"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
      <path
        d="M15 38.5C21.5 34.5 27 34.5 32 37.5C37 40.5 42.5 40.5 49 36.5"
        stroke="#38bdf8"
        strokeWidth="3.2"
        strokeLinecap="round"
      />
    </svg>
  );
}
