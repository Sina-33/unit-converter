import {
  createContext,
  useCallback,
  useContext,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { useTranslation } from "react-i18next";

import { ApiError } from "../api/client";
import { Icon } from "../components/Icon";

type ToastKind = "info" | "success" | "error";

interface Toast {
  id: number;
  kind: ToastKind;
  title: string;
  detail?: string;
}

interface ToastContextValue {
  notify: (title: string, options?: { detail?: string; kind?: ToastKind }) => void;
  /** Renders an ApiError with its user-safe message and request id. */
  notifyError: (error: unknown, fallback: string) => void;
}

const ToastContext = createContext<ToastContextValue | null>(null);

const TIMEOUT_MS = 6000;

export function ToastProvider({ children }: { children: ReactNode }) {
  const [toasts, setToasts] = useState<Toast[]>([]);
  const nextId = useRef(1);
  const { t } = useTranslation();

  const dismiss = useCallback((id: number) => {
    setToasts((current) => current.filter((toast) => toast.id !== id));
  }, []);

  const notify = useCallback(
    (title: string, options?: { detail?: string; kind?: ToastKind }) => {
      const id = nextId.current++;
      setToasts((current) => [
        ...current.slice(-3),
        { id, kind: options?.kind ?? "info", title, detail: options?.detail },
      ]);
      window.setTimeout(() => dismiss(id), TIMEOUT_MS);
    },
    [dismiss],
  );

  const notifyError = useCallback(
    (error: unknown, fallback: string) => {
      if (error instanceof ApiError) {
        notify(error.message || fallback, {
          kind: "error",
          // The request id is what turns a support message into something
          // traceable in the server logs.
          detail: error.requestId ? t("errors.requestId", { id: error.requestId }) : undefined,
        });
        return;
      }
      notify(fallback, { kind: "error", detail: t("errors.network") });
    },
    [notify, t],
  );

  const value = useMemo(() => ({ notify, notifyError }), [notify, notifyError]);

  return (
    <ToastContext.Provider value={value}>
      {children}
      {/* Assertive would interrupt a screen reader mid-sentence; these are
          confirmations and recoverable errors, not alarms. */}
      <div className="toast-region" role="status" aria-live="polite">
        {toasts.map((toast) => (
          <div key={toast.id} className={`toast toast--${toast.kind}`}>
            <Icon
              name={toast.kind === "error" ? "alert" : toast.kind === "success" ? "check" : "info"}
              className={
                toast.kind === "error" ? "text-danger" : toast.kind === "success" ? "text-success" : ""
              }
            />
            <div className="toast__body">
              <div className="toast__title">{toast.title}</div>
              {toast.detail && <div className="toast__detail">{toast.detail}</div>}
            </div>
            <button
              type="button"
              className="icon-btn"
              onClick={() => dismiss(toast.id)}
              aria-label={t("common.dismiss")}
            >
              <Icon name="x" />
            </button>
          </div>
        ))}
      </div>
    </ToastContext.Provider>
  );
}

export function useToast(): ToastContextValue {
  const context = useContext(ToastContext);
  if (!context) throw new Error("useToast must be used inside ToastProvider");
  return context;
}
