import * as React from "react";
import { createPortal } from "react-dom";
import { Calendar, ChevronLeft, ChevronRight, X } from "lucide-react";
import { cn } from "@/lib/utils";

const JALALI_MONTHS = [
  "فروردین",
  "اردیبهشت",
  "خرداد",
  "تیر",
  "مرداد",
  "شهریور",
  "مهر",
  "آبان",
  "آذر",
  "دی",
  "بهمن",
  "اسفند",
];

const WEEKDAYS = ["ش", "ی", "د", "س", "چ", "پ", "ج"];

const faDigits = (v: string | number) =>
  String(v).replace(/\d/g, (d) => "۰۱۲۳۴۵۶۷۸۹"[Number(d)]);

const pad2 = (n: number) => (n < 10 ? "0" + n : String(n));

// Accurate Jalaali <-> Gregorian conversion (Borkowski / jalaali-js algorithm)
function div(a: number, b: number) {
  return Math.trunc(a / b);
}
function mod(a: number, b: number) {
  return a - Math.trunc(a / b) * b;
}

function jalCal(jy: number) {
  const breaks = [
    -61, 9, 38, 199, 426, 686, 756, 818, 1111, 1181, 1210, 1635, 2060, 2097, 2192, 2262, 2324,
    2394, 2456, 3178,
  ];
  const gy = jy + 621;
  let leapJ = -14;
  let jp = breaks[0];
  let jump = 0;
  for (let i = 1; i < breaks.length; i++) {
    const jm = breaks[i];
    jump = jm - jp;
    if (jy < jm) break;
    leapJ = leapJ + div(jump, 33) * 8 + div(mod(jump, 33), 4);
    jp = jm;
  }
  let n = jy - jp;
  leapJ = leapJ + div(n, 33) * 8 + div(mod(n, 33) + 3, 4);
  if (mod(jump, 33) === 4 && jump - n === 4) leapJ += 1;
  const leapG = div(gy, 4) - div((div(gy, 100) + 1) * 3, 4) - 150;
  const march = 20 + leapJ - leapG;
  if (jump - n < 6) n = n - jump + div(jump + 4, 33) * 33;
  let leap = mod(mod(n + 1, 33) - 1, 4);
  if (leap === -1) leap = 4;
  return { leap, gy, march };
}

function isJalaliLeap(jy: number) {
  return jalCal(jy).leap === 0;
}

function jalaliMonthLength(jy: number, jm: number) {
  if (jm <= 6) return 31;
  if (jm <= 11) return 30;
  return isJalaliLeap(jy) ? 30 : 29;
}

function g2d(gy: number, gm: number, gd: number) {
  let d =
    div((gy + div(gm - 8, 6) + 100100) * 1461, 4) +
    div(153 * mod(gm + 9, 12) + 2, 5) +
    gd -
    34840408;
  d = d - div(div(gy + 100100 + div(gm - 8, 6), 100) * 3, 4) + 752;
  return d;
}

function d2g(jdn: number) {
  let j = 4 * jdn + 139361631;
  j = j + div(div(4 * jdn + 183187720, 146097) * 3, 4) * 4 - 3908;
  const i = div(mod(j, 1461), 4) * 5 + 308;
  const gd = div(mod(i, 153), 5) + 1;
  const gm = mod(div(i, 153), 12) + 1;
  const gy = div(j, 1461) - 100100 + div(8 - gm, 6);
  return { gy, gm, gd };
}

function j2d(jy: number, jm: number, jd: number) {
  const r = jalCal(jy);
  return g2d(r.gy, 3, r.march) + (jm - 1) * 31 - div(jm, 7) * (jm - 7) + jd - 1;
}

function d2j(jdn: number) {
  const gy = d2g(jdn).gy;
  let jy = gy - 621;
  const r = jalCal(jy);
  const jdn1f = g2d(gy, 3, r.march);
  let k = jdn - jdn1f;
  let jm: number;
  let jd: number;
  if (k >= 0) {
    if (k <= 185) {
      jm = 1 + div(k, 31);
      jd = mod(k, 31) + 1;
      return { jy, jm, jd };
    } else {
      k -= 186;
    }
  } else {
    jy -= 1;
    k += 179;
    if (r.leap === 1) k += 1;
  }
  jm = 7 + div(k, 30);
  jd = mod(k, 30) + 1;
  return { jy, jm, jd };
}

function gregorianToJalali(gy: number, gm: number, gd: number) {
  return d2j(g2d(gy, gm, gd));
}

function jalaliToGregorian(jy: number, jm: number, jd: number) {
  return d2g(j2d(jy, jm, jd));
}

function parseISO(iso: string): { jy: number; jm: number; jd: number } | null {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(iso.trim());
  if (!m) return null;
  const gy = Number(m[1]);
  const gm = Number(m[2]);
  const gd = Number(m[3]);
  if (!gy || gm < 1 || gm > 12 || gd < 1 || gd > 31) return null;
  return gregorianToJalali(gy, gm, gd);
}

function formatISO(jy: number, jm: number, jd: number) {
  const { gy, gm, gd } = jalaliToGregorian(jy, jm, jd);
  return `${gy}-${pad2(gm)}-${pad2(gd)}`;
}

function todayJalali() {
  const now = new Date();
  const iso = new Intl.DateTimeFormat("en-CA", {
    timeZone: "Asia/Tehran",
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
  }).format(now);
  return parseISO(iso) || gregorianToJalali(now.getFullYear(), now.getMonth() + 1, now.getDate());
}

// Saturday = 0, Sunday = 1, ..., Friday = 6
function firstWeekdayOfJalaliMonth(jy: number, jm: number) {
  const { gy, gm, gd } = jalaliToGregorian(jy, jm, 1);
  const jsDay = new Date(Date.UTC(gy, gm - 1, gd)).getUTCDay(); // 0=Sun..6=Sat
  return (jsDay + 1) % 7;
}

export function JalaliDatePicker({
  value,
  onChange,
  placeholder = "انتخاب تاریخ",
  className,
}: {
  value: string;
  onChange: (isoDate: string) => void;
  placeholder?: string;
  className?: string;
}) {
  const selected = React.useMemo(() => parseISO(value), [value]);
  const today = React.useMemo(() => todayJalali(), []);

  const [open, setOpen] = React.useState(false);
  const [viewYear, setViewYear] = React.useState(selected?.jy ?? today.jy);
  const [viewMonth, setViewMonth] = React.useState(selected?.jm ?? today.jm);
  const [pos, setPos] = React.useState<{ top: number; left: number }>({ top: 0, left: 0 });

  const triggerRef = React.useRef<HTMLButtonElement>(null);
  const popoverRef = React.useRef<HTMLDivElement>(null);

  React.useEffect(() => {
    if (selected) {
      setViewYear(selected.jy);
      setViewMonth(selected.jm);
    }
  }, [selected?.jy, selected?.jm]);

  const updatePosition = React.useCallback(() => {
    const el = triggerRef.current;
    if (!el) return;
    const rect = el.getBoundingClientRect();
    const popW = 280;
    const popH = 330;
    let left = rect.right - popW;
    if (left < 12) left = 12;
    if (left + popW > window.innerWidth - 12) left = window.innerWidth - popW - 12;
    let top = rect.bottom + 8;
    if (top + popH > window.innerHeight - 12 && rect.top - popH - 8 > 12) {
      top = rect.top - popH - 8;
    }
    setPos({ top, left });
  }, []);

  React.useEffect(() => {
    if (!open) return;
    updatePosition();
    const onScrollOrResize = () => updatePosition();
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setOpen(false);
    };
    const onClickOutside = (e: MouseEvent) => {
      const target = e.target as Node;
      if (
        triggerRef.current &&
        !triggerRef.current.contains(target) &&
        popoverRef.current &&
        !popoverRef.current.contains(target)
      ) {
        setOpen(false);
      }
    };
    window.addEventListener("resize", onScrollOrResize);
    window.addEventListener("scroll", onScrollOrResize, true);
    window.addEventListener("keydown", onKey);
    document.addEventListener("mousedown", onClickOutside);
    return () => {
      window.removeEventListener("resize", onScrollOrResize);
      window.removeEventListener("scroll", onScrollOrResize, true);
      window.removeEventListener("keydown", onKey);
      document.removeEventListener("mousedown", onClickOutside);
    };
  }, [open, updatePosition]);

  const prevMonth = () => {
    if (viewMonth === 1) {
      setViewMonth(12);
      setViewYear((y) => y - 1);
    } else {
      setViewMonth((m) => m - 1);
    }
  };

  const nextMonth = () => {
    if (viewMonth === 12) {
      setViewMonth(1);
      setViewYear((y) => y + 1);
    } else {
      setViewMonth((m) => m + 1);
    }
  };

  const daysInMonth = jalaliMonthLength(viewYear, viewMonth);
  const startOffset = firstWeekdayOfJalaliMonth(viewYear, viewMonth);
  const cells: (number | null)[] = [
    ...Array(startOffset).fill(null),
    ...Array.from({ length: daysInMonth }, (_, i) => i + 1),
  ];

  const displayLabel = selected
    ? faDigits(`${selected.jy}/${pad2(selected.jm)}/${pad2(selected.jd)}`)
    : placeholder;

  return (
    <div className={cn("relative inline-block", className)}>
      <button
        ref={triggerRef}
        type="button"
        onClick={() => setOpen((o) => !o)}
        className={cn(
          "flex h-9 w-40 items-center justify-between gap-2 rounded-xl border border-white/10 bg-zinc-950/75 px-3 text-xs transition-all duration-150 hover:border-white/20 focus:border-sky-500/60 focus:outline-none focus:ring-2 focus:ring-sky-500/20 cursor-pointer",
          selected ? "text-zinc-100" : "text-zinc-500"
        )}
      >
        <span className="flex items-center gap-2 truncate">
          <Calendar className="h-3.5 w-3.5 shrink-0 text-sky-400" />
          <span className="tabular">{displayLabel}</span>
        </span>
        {selected && (
          <span
            role="button"
            aria-label="پاک کردن تاریخ"
            onClick={(e) => {
              e.stopPropagation();
              onChange("");
            }}
            className="rounded-md p-0.5 text-zinc-500 hover:bg-white/10 hover:text-zinc-200"
          >
            <X className="h-3 w-3" />
          </span>
        )}
      </button>

      {open &&
        createPortal(
          <div
            ref={popoverRef}
            dir="rtl"
            style={{ top: pos.top, left: pos.left }}
            className="animate-modal fixed z-[110] w-[280px] rounded-2xl border border-white/10 bg-[#111114]/95 p-3.5 shadow-2xl backdrop-blur-xl"
          >
            {/* Header */}
            <div className="mb-3 flex items-center justify-between gap-1">
              <button
                type="button"
                onClick={prevMonth}
                className="flex h-7 w-7 items-center justify-center rounded-lg text-zinc-400 hover:bg-white/[0.08] hover:text-white cursor-pointer"
                aria-label="ماه قبل"
              >
                <ChevronRight className="h-4 w-4" />
              </button>

              <div className="flex items-center gap-1.5 text-xs font-bold text-zinc-100">
                <span>{JALALI_MONTHS[viewMonth - 1]}</span>
                <select
                  value={viewYear}
                  onChange={(e) => setViewYear(Number(e.target.value))}
                  className="rounded-lg border border-white/10 bg-zinc-900 px-1.5 py-0.5 text-xs font-semibold text-sky-300 focus:outline-none cursor-pointer"
                >
                  {Array.from({ length: 11 }, (_, i) => today.jy - 5 + i).map((y) => (
                    <option key={y} value={y}>
                      {faDigits(y)}
                    </option>
                  ))}
                </select>
              </div>

              <button
                type="button"
                onClick={nextMonth}
                className="flex h-7 w-7 items-center justify-center rounded-lg text-zinc-400 hover:bg-white/[0.08] hover:text-white cursor-pointer"
                aria-label="ماه بعد"
              >
                <ChevronLeft className="h-4 w-4" />
              </button>
            </div>

            {/* Weekday Header */}
            <div className="mb-1.5 grid grid-cols-7 gap-1 text-center text-[11px] font-medium text-zinc-500">
              {WEEKDAYS.map((w) => (
                <div key={w} className="py-1">
                  {w}
                </div>
              ))}
            </div>

            {/* Day Grid */}
            <div className="grid grid-cols-7 gap-1 text-center">
              {cells.map((day, idx) => {
                if (day === null) return <div key={`e-${idx}`} />;
                const isSelected =
                  selected?.jy === viewYear && selected?.jm === viewMonth && selected?.jd === day;
                const isToday =
                  today.jy === viewYear && today.jm === viewMonth && today.jd === day;
                return (
                  <button
                    key={day}
                    type="button"
                    onClick={() => {
                      onChange(formatISO(viewYear, viewMonth, day));
                      setOpen(false);
                    }}
                    className={cn(
                      "flex h-8 w-8 items-center justify-center rounded-xl text-xs tabular transition-all cursor-pointer",
                      isSelected
                        ? "bg-sky-500 font-bold text-zinc-950 shadow-[0_0_12px_rgba(14,165,233,0.45)]"
                        : isToday
                          ? "border border-emerald-400/50 bg-emerald-500/10 font-semibold text-emerald-300 hover:bg-emerald-500/20"
                          : "text-zinc-200 hover:bg-white/[0.08]"
                    )}
                  >
                    {faDigits(day)}
                  </button>
                );
              })}
            </div>

            {/* Footer */}
            <div className="mt-3 flex items-center justify-between border-t border-white/[0.07] pt-2.5 text-[11px]">
              <button
                type="button"
                onClick={() => {
                  setViewYear(today.jy);
                  setViewMonth(today.jm);
                  onChange(formatISO(today.jy, today.jm, today.jd));
                  setOpen(false);
                }}
                className="rounded-lg px-2 py-1 font-medium text-sky-400 hover:bg-sky-500/10 cursor-pointer"
              >
                امروز ({faDigits(`${today.jy}/${pad2(today.jm)}/${pad2(today.jd)}`)})
              </button>
              <button
                type="button"
                onClick={() => {
                  onChange("");
                  setOpen(false);
                }}
                className="rounded-lg px-2 py-1 text-zinc-400 hover:bg-white/[0.06] hover:text-zinc-200 cursor-pointer"
              >
                پاک کردن
              </button>
            </div>
          </div>,
          document.body
        )}
    </div>
  );
}
