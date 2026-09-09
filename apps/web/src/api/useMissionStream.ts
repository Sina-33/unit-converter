import { useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useRef, useState } from "react";

import { streamEvents } from "./client";
import { keys } from "./hooks";
import type { AgentEvent, MissionStatus } from "./types";

/**
 * Live mission execution.
 *
 * The durable event log in PostgreSQL is the source of truth; this is a live
 * tail of it. The hook seeds from whatever the events query already fetched,
 * then streams anything newer, passing the highest sequence it has seen as
 * `Last-Event-ID` so a reconnect replays exactly the gap and nothing else.
 *
 * Deduplication by sequence is not belt-and-braces: a reconnect that races the
 * seed query legitimately delivers the same event twice, and a timeline that
 * showed "delegated to knowledge-agent" twice would misrepresent the run.
 */

export type StreamState = "connecting" | "open" | "closed" | "error";

interface Options {
  missionId: string;
  /** Seed events already loaded through the paginated endpoint. */
  seed: AgentEvent[] | undefined;
  /** Terminal missions have nothing left to stream. */
  status: MissionStatus | undefined;
}

const TERMINAL: MissionStatus[] = ["completed", "failed", "cancelled"];

export function useMissionStream({ missionId, seed, status }: Options) {
  const queryClient = useQueryClient();
  const [events, setEvents] = useState<AgentEvent[]>([]);
  const [state, setState] = useState<StreamState>("connecting");
  const seenRef = useRef<Set<number>>(new Set());
  const lastSeqRef = useRef(0);

  // Seeding replaces rather than merges: the seed is the authoritative
  // history, and anything the stream delivered early is inside it.
  useEffect(() => {
    if (!seed) return;
    const seen = new Set<number>();
    for (const event of seed) seen.add(event.seq);
    seenRef.current = seen;
    lastSeqRef.current = seed.reduce((max, event) => Math.max(max, event.seq), 0);
    setEvents(seed);
  }, [seed]);

  const append = useCallback((event: AgentEvent) => {
    if (seenRef.current.has(event.seq)) return;
    seenRef.current.add(event.seq);
    lastSeqRef.current = Math.max(lastSeqRef.current, event.seq);
    setEvents((current) => [...current, event].sort((a, b) => a.seq - b.seq));
  }, []);

  useEffect(() => {
    if (!missionId || !seed) return;
    if (status && TERMINAL.includes(status)) {
      setState("closed");
      return;
    }

    const controller = new AbortController();
    let cancelled = false;
    let attempt = 0;
    let timer: number | undefined;

    const connect = async () => {
      if (cancelled) return;
      setState(attempt === 0 ? "connecting" : "error");
      try {
        await streamEvents(`/stream/missions/${missionId}/events`, {
          signal: controller.signal,
          lastEventId: lastSeqRef.current,
          onOpen: () => {
            attempt = 0;
            setState("open");
          },
          onMessage: (message) => {
            const seq = Number(message.id);
            if (!Number.isFinite(seq)) return;
            let payload: Record<string, unknown> = {};
            try {
              payload = JSON.parse(message.data) as Record<string, unknown>;
            } catch {
              // A frame we cannot parse is dropped rather than rendered as
              // an empty step; the durable log still has it.
              return;
            }
            append({
              id: `${missionId}-${seq}`,
              mission_id: missionId,
              seq,
              type: message.event,
              payload,
              created_at: new Date().toISOString(),
            });

            // Terminal events change data other views hold, so those caches
            // are invalidated rather than left stale behind a tab.
            if (
              message.event.startsWith("mission.") ||
              message.event === "approval.required" ||
              message.event === "retrieval.completed"
            ) {
              void queryClient.invalidateQueries({ queryKey: keys.mission(null, missionId).slice(0, 1) });
              void queryClient.invalidateQueries({ queryKey: ["mission"] });
              void queryClient.invalidateQueries({ queryKey: ["mission-evidence"] });
              void queryClient.invalidateQueries({ queryKey: ["mission-reports"] });
              void queryClient.invalidateQueries({ queryKey: ["mission-artifacts"] });
              void queryClient.invalidateQueries({ queryKey: ["mission-claims"] });
            }
          },
        });
        if (!cancelled) setState("closed");
      } catch (error) {
        if (cancelled || controller.signal.aborted) return;
        setState("error");
        // Exponential backoff to 30s. The server closes the stream when a
        // mission finishes, so an immediate reconnect loop on a completed
        // mission would hammer the gateway.
        attempt += 1;
        const delay = Math.min(1000 * 2 ** (attempt - 1), 30_000);
        timer = window.setTimeout(connect, delay);
        void error;
      }
    };

    void connect();
    return () => {
      cancelled = true;
      controller.abort();
      if (timer) window.clearTimeout(timer);
    };
  }, [missionId, seed, status, append, queryClient]);

  return { events, state };
}
