import { useTranslation } from "react-i18next";

import type { AgentEvent } from "../api/types";
import { formatTime } from "../utils/format";
import { Icon, type IconName } from "./Icon";

/**
 * The execution timeline.
 *
 * Every entry corresponds to an event the agent runtime actually emitted and
 * the control plane persisted. Nothing here is synthesised to fill a gap, and
 * there is no simulated progress: a mission that is thinking shows its last
 * real step, not an invented one.
 *
 * Model reasoning never reaches this view. What is shown is operational state —
 * which agent, which tool, which query, how many sources — because that is what
 * the event payloads carry.
 */

type Tone = "default" | "active" | "success" | "danger" | "warning";

interface Rendered {
  icon: IconName;
  tone: Tone;
  title: string;
  detail?: string;
}

function str(payload: Record<string, unknown>, key: string): string | undefined {
  const value = payload[key];
  return typeof value === "string" && value.length > 0 ? value : undefined;
}

function num(payload: Record<string, unknown>, key: string): number | undefined {
  const value = payload[key];
  return typeof value === "number" ? value : undefined;
}

export function describeEvent(
  event: AgentEvent,
  t: (key: string, options?: Record<string, unknown>) => string,
): Rendered {
  const payload = event.payload ?? {};

  switch (event.type) {
    case "mission.started":
      return {
        icon: "play",
        tone: "active",
        title: t("events.mission.started"),
        detail: str(payload, "objective"),
      };
    case "mission.completed":
      return { icon: "check", tone: "success", title: t("events.mission.completed") };
    case "mission.failed":
      return {
        icon: "alert",
        tone: "danger",
        title: t("events.mission.failed"),
        detail: str(payload, "error"),
      };
    case "mission.cancelled":
      return { icon: "stop", tone: "warning", title: t("events.mission.cancelled") };
    case "plan.updated": {
      const todos = Array.isArray(payload.todos) ? payload.todos.length : 0;
      return {
        icon: "dashboard",
        tone: "default",
        title: t("events.plan.updated"),
        detail: todos > 0 ? `${todos}` : undefined,
      };
    }
    case "subagent.started":
      return {
        icon: "agent",
        tone: "active",
        title: t("events.subagent.started", { agent: str(payload, "agent") ?? "?" }),
        detail: str(payload, "task"),
      };
    case "subagent.completed":
      return {
        icon: "agent",
        tone: "success",
        title: t("events.subagent.completed", { agent: str(payload, "agent") ?? "" }).trim(),
        detail: str(payload, "summary"),
      };
    case "subagent.failed":
      return {
        icon: "agent",
        tone: "danger",
        title: t("events.subagent.failed"),
        detail: str(payload, "summary"),
      };
    case "retrieval.started":
      return {
        icon: "search",
        tone: "active",
        title: t("events.retrieval.started"),
        detail: str(payload, "query"),
      };
    case "retrieval.completed": {
      const count = num(payload, "source_count") ?? 0;
      const strength = str(payload, "evidence_strength");
      return {
        icon: "database",
        tone: strength === "weak" ? "warning" : "success",
        title: t("events.retrieval.completed", { count }),
        detail:
          strength === "weak"
            ? t("events.evidenceWeak")
            : strength === "strong"
              ? t("events.evidenceStrong")
              : undefined,
      };
    }
    case "tool.started":
      return {
        icon: "tool",
        tone: "active",
        title: t("events.tool.started", { tool: str(payload, "tool") ?? "" }),
        detail: describeArgs(payload.arguments),
      };
    case "tool.completed":
      return {
        icon: "tool",
        tone: "success",
        title: t("events.tool.completed", { tool: str(payload, "tool") ?? "" }),
        detail: str(payload, "result"),
      };
    case "tool.failed":
      return {
        icon: "tool",
        tone: "danger",
        title: t("events.tool.failed", { tool: str(payload, "tool") ?? "" }),
        detail: str(payload, "result"),
      };
    case "approval.required":
      return {
        icon: "approval",
        tone: "warning",
        title: t("events.approval.required"),
        detail: str(payload, "prompt"),
      };
    case "approval.resolved":
      return {
        icon: "approval",
        tone: "default",
        title: t("events.approval.resolved", { decision: str(payload, "decision") ?? "" }),
      };
    default:
      return { icon: "info", tone: "default", title: t("events.unknown", { type: event.type }) };
  }
}

function describeArgs(value: unknown): string | undefined {
  if (!value || typeof value !== "object") return undefined;
  const entries = Object.entries(value as Record<string, unknown>).slice(0, 3);
  if (entries.length === 0) return undefined;
  return entries.map(([key, item]) => `${key}: ${String(item)}`).join(" · ");
}

export function Timeline({ events }: { events: AgentEvent[] }) {
  const { t, i18n } = useTranslation();

  return (
    <div className="timeline">
      {events.map((event) => {
        const rendered = describeEvent(event, t);
        return (
          <div
            key={`${event.seq}-${event.type}`}
            className={`event ${rendered.tone === "default" ? "" : `event--${rendered.tone}`}`.trim()}
          >
            <div className="event__marker">
              <Icon name={rendered.icon} size={14} />
            </div>
            <div className="event__body">
              <div className="row row--between" style={{ gap: "var(--space-3)" }}>
                <span className="event__title">{rendered.title}</span>
                <span className="event__time">{formatTime(event.created_at, i18n.language)}</span>
              </div>
              {rendered.detail && <div className="event__detail">{rendered.detail}</div>}
            </div>
          </div>
        );
      })}
    </div>
  );
}

/** The supervisor's todo list, rebuilt from the newest plan.updated event. */
export function PlanView({ events }: { events: AgentEvent[] }) {
  const { t } = useTranslation();
  const latest = [...events].reverse().find((event) => event.type === "plan.updated");
  const todos = Array.isArray(latest?.payload?.todos)
    ? (latest.payload.todos as { content?: string; status?: string }[])
    : [];

  if (todos.length === 0) {
    return (
      <div className="empty">
        <Icon name="dashboard" size={30} className="empty__icon" />
        <strong>{t("mission.noPlan")}</strong>
        <p>{t("mission.noPlanBody")}</p>
      </div>
    );
  }

  const done = todos.filter((todo) => todo.status === "completed").length;

  return (
    <div className="stack">
      <div className="row row--between">
        <span className="small muted">
          {done} / {todos.length}
        </span>
        <div className="progress grow" style={{ maxWidth: 240 }}>
          <div
            className="progress__bar"
            style={{ width: `${todos.length ? (done / todos.length) * 100 : 0}%` }}
          />
        </div>
      </div>
      <div>
        {todos.map((todo, index) => (
          <div key={`${index}-${todo.content}`} className={`todo todo--${todo.status ?? "pending"}`}>
            <span className="todo__mark">
              <Icon name="check" size={11} />
            </span>
            <span className="todo__text">{todo.content}</span>
          </div>
        ))}
      </div>
    </div>
  );
}
