import React, { createContext, useCallback, useContext, useRef, useState } from "react";
import { Check, AlertCircle, Info } from "lucide-react";

type ToastKind = "success" | "error" | "info";

interface ToastState {
  id: number;
  message: string;
  kind: ToastKind;
}

interface ToastContextValue {
  toast: (message: string, kind?: ToastKind) => void;
}

const ToastContext = createContext<ToastContextValue>({ toast: () => {} });

export function ToastProvider({ children }: { children: React.ReactNode }) {
  const [item, setItem] = useState<ToastState | null>(null);
  const timerRef = useRef<number | null>(null);

  const toast = useCallback((message: string, kind: ToastKind = "success") => {
    if (timerRef.current) window.clearTimeout(timerRef.current);
    setItem({ id: Date.now(), message, kind });
    timerRef.current = window.setTimeout(() => {
      setItem(null);
    }, 3000);
  }, []);

  const dismiss = useCallback(() => {
    if (timerRef.current) window.clearTimeout(timerRef.current);
    setItem(null);
  }, []);

  return (
    <ToastContext.Provider value={{ toast }}>
      {children}
      {item && (
        <div
          key={item.id}
          role="status"
          onClick={dismiss}
          title="بستن"
          className="animate-toast fixed bottom-6 left-1/2 z-[100] flex max-w-[92vw] -translate-x-1/2 items-center gap-2.5 rounded-full border border-white/12 bg-zinc-900/95 px-4 py-2.5 text-xs font-medium text-zinc-100 shadow-2xl backdrop-blur-md cursor-pointer transition-opacity hover:opacity-90"
        >
          {item.kind === "success" && (
            <span className="flex h-5 w-5 items-center justify-center rounded-full bg-emerald-500/20 text-emerald-400">
              <Check className="h-3 w-3" />
            </span>
          )}
          {item.kind === "error" && (
            <span className="flex h-5 w-5 items-center justify-center rounded-full bg-red-500/20 text-red-400">
              <AlertCircle className="h-3 w-3" />
            </span>
          )}
          {item.kind === "info" && (
            <span className="flex h-5 w-5 items-center justify-center rounded-full bg-sky-500/20 text-sky-400">
              <Info className="h-3 w-3" />
            </span>
          )}
          <span>{item.message}</span>
        </div>
      )}
    </ToastContext.Provider>
  );
}

export function useToast() {
  return useContext(ToastContext);
}
