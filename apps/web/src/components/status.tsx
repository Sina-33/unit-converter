import { useTranslation } from "react-i18next";

import type { DocumentStatus, MissionStatus, VerificationState } from "../api/types";
import { Badge } from "./ui";

/**
 * Status vocabulary.
 *
 * Colour is never the only signal: every badge carries a translated label, so
 * the mapping below is reinforcement for people who can use it rather than the
 * information itself.
 */

const MISSION_TONES: Record<
  MissionStatus,
  { tone: "neutral" | "success" | "warning" | "danger" | "info" | "primary"; live: boolean }
> = {
  queued: { tone: "neutral", live: false },
  planning: { tone: "info", live: true },
  running: { tone: "primary", live: true },
  awaiting_approval: { tone: "warning", live: true },
  completed: { tone: "success", live: false },
  failed: { tone: "danger", live: false },
  cancelled: { tone: "neutral", live: false },
};

export function MissionStatusBadge({ status }: { status: MissionStatus }) {
  const { t } = useTranslation();
  const config = MISSION_TONES[status] ?? MISSION_TONES.queued;
  return (
    <Badge tone={config.tone} live={config.live} dot>
      {t(`mission.status.${status}`)}
    </Badge>
  );
}

const DOCUMENT_TONES: Record<
  DocumentStatus,
  { tone: "neutral" | "success" | "warning" | "danger" | "info"; live: boolean }
> = {
  pending: { tone: "neutral", live: false },
  parsing: { tone: "info", live: true },
  chunking: { tone: "info", live: true },
  embedding: { tone: "info", live: true },
  indexed: { tone: "success", live: false },
  failed: { tone: "danger", live: false },
};

export function DocumentStatusBadge({ status }: { status: DocumentStatus }) {
  const { t } = useTranslation();
  const config = DOCUMENT_TONES[status] ?? DOCUMENT_TONES.pending;
  return (
    <Badge tone={config.tone} live={config.live} dot>
      {t(`knowledge.docStatus.${status}`)}
    </Badge>
  );
}

/**
 * A verification verdict.
 *
 * The label text comes from the state itself rather than a translated string:
 * these are the exact enum values the verification agent recorded, and showing
 * them verbatim keeps the UI honest about what is stored. The colour carries
 * the severity.
 */
export function VerdictBadge({ state }: { state: VerificationState }) {
  const label = state.replace(/_/g, " ");
  return <span className={`verdict verdict--${state}`}>{label}</span>;
}
