import type { ApiErrorBody, Session } from "./types";

/**
 * The API client.
 *
 * Three responsibilities beyond `fetch`: it attaches the access token and the
 * active workspace to every request, it refreshes a expired access token once
 * and replays the request, and it turns the server's error envelope into a
 * typed exception the UI can render.
 *
 * Tokens live in memory with a localStorage mirror for the refresh token only.
 * The refresh token is the one credential that has to survive a reload; the
 * access token is short-lived and is re-derived from it. Mission state is never
 * cached client-side — the server is the source of truth for everything the
 * product shows.
 */

const ACCESS_KEY = "agentos.access";
const REFRESH_KEY = "agentos.refresh";
const WORKSPACE_KEY = "agentos.workspace";

export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly fields: Record<string, string>;
  readonly requestId?: string;

  constructor(status: number, body: ApiErrorBody["error"] | undefined, fallback: string) {
    super(body?.message ?? fallback);
    this.name = "ApiError";
    this.status = status;
    this.code = body?.code ?? "unknown_error";
    this.fields = body?.fields ?? {};
    this.requestId = body?.request_id;
  }

  /** Whether re-authenticating could plausibly fix this. */
  get isAuthError(): boolean {
    return this.status === 401;
  }
}

type Listener = (authenticated: boolean) => void;

class TokenStore {
  private access: string | null = null;
  private refresh: string | null = null;
  private workspace: string | null = null;
  private listeners = new Set<Listener>();

  constructor() {
    this.refresh = safeRead(REFRESH_KEY);
    this.access = safeRead(ACCESS_KEY);
    this.workspace = safeRead(WORKSPACE_KEY);
  }

  get accessToken() {
    return this.access;
  }
  get refreshToken() {
    return this.refresh;
  }
  get workspaceId() {
    return this.workspace;
  }

  setSession(session: Session | { access_token: string; refresh_token: string }) {
    this.access = session.access_token;
    this.refresh = session.refresh_token;
    safeWrite(ACCESS_KEY, this.access);
    safeWrite(REFRESH_KEY, this.refresh);
    this.emit(true);
  }

  setWorkspace(id: string | null) {
    this.workspace = id;
    safeWrite(WORKSPACE_KEY, id);
  }

  clear() {
    this.access = null;
    this.refresh = null;
    safeWrite(ACCESS_KEY, null);
    safeWrite(REFRESH_KEY, null);
    this.emit(false);
  }

  subscribe(listener: Listener) {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  }

  private emit(authenticated: boolean) {
    for (const listener of this.listeners) listener(authenticated);
  }
}

function safeRead(key: string): string | null {
  try {
    return localStorage.getItem(key);
  } catch {
    // Private browsing or blocked storage: the session simply does not
    // survive a reload, which is a degraded experience rather than a broken one.
    return null;
  }
}

function safeWrite(key: string, value: string | null) {
  try {
    if (value === null) localStorage.removeItem(key);
    else localStorage.setItem(key, value);
  } catch {
    /* ignored, see safeRead */
  }
}

export const tokens = new TokenStore();

const BASE = "/api/v1";

interface RequestOptions {
  method?: string;
  body?: unknown;
  /** Set false for endpoints that are not workspace-scoped. */
  workspace?: boolean;
  signal?: AbortSignal;
  headers?: Record<string, string>;
}

let refreshInFlight: Promise<boolean> | null = null;

/**
 * Refresh the access token, coalescing concurrent attempts.
 *
 * Without the shared promise, a page that fires six queries at once would send
 * six refreshes; the server's reuse detection would see five of them as
 * replays of a rotated token and revoke the whole family — logging the user
 * out precisely when their session was about to be renewed.
 */
async function refreshAccessToken(): Promise<boolean> {
  if (refreshInFlight) return refreshInFlight;
  const refreshToken = tokens.refreshToken;
  if (!refreshToken) return false;

  refreshInFlight = (async () => {
    try {
      const response = await fetch(`${BASE}/auth/refresh`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ refresh_token: refreshToken }),
      });
      if (!response.ok) {
        tokens.clear();
        return false;
      }
      tokens.setSession((await response.json()) as Session);
      return true;
    } catch {
      return false;
    } finally {
      refreshInFlight = null;
    }
  })();
  return refreshInFlight;
}

function buildHeaders(options: RequestOptions, isJson: boolean): Headers {
  const headers = new Headers(options.headers);
  if (isJson) headers.set("Content-Type", "application/json");
  const access = tokens.accessToken;
  if (access) headers.set("Authorization", `Bearer ${access}`);
  if (options.workspace !== false && tokens.workspaceId) {
    headers.set("X-Workspace-ID", tokens.workspaceId);
  }
  return headers;
}

export async function request<T>(path: string, options: RequestOptions = {}): Promise<T> {
  const isJson = options.body !== undefined && !(options.body instanceof FormData);
  const init: RequestInit = {
    method: options.method ?? "GET",
    headers: buildHeaders(options, isJson),
    signal: options.signal ?? null,
  };
  if (options.body instanceof FormData) init.body = options.body;
  else if (options.body !== undefined) init.body = JSON.stringify(options.body);

  let response = await fetch(`${BASE}${path}`, init);

  // One retry after a refresh. A second 401 means the refresh token is gone
  // too, and retrying again would loop.
  if (response.status === 401 && tokens.refreshToken) {
    if (await refreshAccessToken()) {
      response = await fetch(`${BASE}${path}`, {
        ...init,
        headers: buildHeaders(options, isJson),
      });
    }
  }

  if (response.status === 204) return undefined as T;

  const text = await response.text();
  const parsed = text ? safeJson(text) : undefined;

  if (!response.ok) {
    const body = (parsed as ApiErrorBody | undefined)?.error;
    if (response.status === 401) tokens.clear();
    throw new ApiError(response.status, body, response.statusText || "Request failed");
  }
  return parsed as T;
}

function safeJson(text: string): unknown {
  try {
    return JSON.parse(text);
  } catch {
    return undefined;
  }
}

/** Download a file through the authorized API and hand it to the browser. */
export async function download(path: string, filename: string): Promise<void> {
  const response = await fetch(`${BASE}${path}`, { headers: buildHeaders({}, false) });
  if (!response.ok) {
    const body = (safeJson(await response.text()) as ApiErrorBody | undefined)?.error;
    throw new ApiError(response.status, body, "Download failed");
  }
  const blob = await response.blob();
  const url = URL.createObjectURL(blob);
  const anchor = document.createElement("a");
  anchor.href = url;
  anchor.download = filename;
  document.body.appendChild(anchor);
  anchor.click();
  anchor.remove();
  // Revoked on the next tick: revoking synchronously can cancel the download
  // in some browsers before it starts.
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

export interface StreamMessage {
  id: string;
  event: string;
  data: string;
}

/**
 * Server-sent events over `fetch`.
 *
 * `EventSource` cannot set request headers, which would force the access token
 * into the query string — where it lands in proxy logs and browser history.
 * Reading the stream from a `fetch` response keeps the token in an
 * Authorization header and lets the caller pass `Last-Event-ID` explicitly for
 * exact resume after a disconnect.
 */
export async function streamEvents(
  path: string,
  options: {
    lastEventId?: number;
    signal: AbortSignal;
    onMessage: (message: StreamMessage) => void;
    onOpen?: () => void;
  },
): Promise<void> {
  const headers = buildHeaders({}, false);
  headers.set("Accept", "text/event-stream");
  if (options.lastEventId && options.lastEventId > 0) {
    headers.set("Last-Event-ID", String(options.lastEventId));
  }

  let response = await fetch(`${BASE}${path}`, { headers, signal: options.signal });
  if (response.status === 401 && (await refreshAccessToken())) {
    const retryHeaders = buildHeaders({}, false);
    retryHeaders.set("Accept", "text/event-stream");
    if (options.lastEventId && options.lastEventId > 0) {
      retryHeaders.set("Last-Event-ID", String(options.lastEventId));
    }
    response = await fetch(`${BASE}${path}`, { headers: retryHeaders, signal: options.signal });
  }

  if (!response.ok || !response.body) {
    throw new ApiError(response.status, undefined, "Event stream unavailable");
  }
  options.onOpen?.();

  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  let buffer = "";

  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      buffer += decoder.decode(value, { stream: true });

      // SSE frames are separated by a blank line. Anything after the last
      // separator is a partial frame and stays in the buffer.
      let separator = buffer.indexOf("\n\n");
      while (separator !== -1) {
        const frame = buffer.slice(0, separator);
        buffer = buffer.slice(separator + 2);
        const message = parseFrame(frame);
        if (message) options.onMessage(message);
        separator = buffer.indexOf("\n\n");
      }
    }
  } finally {
    reader.releaseLock();
  }
}

function parseFrame(frame: string): StreamMessage | null {
  let id = "";
  let event = "message";
  const data: string[] = [];

  for (const line of frame.split("\n")) {
    // Comment frames (": keep-alive") carry no data and are the heartbeat.
    if (!line || line.startsWith(":")) continue;
    const colon = line.indexOf(":");
    const field = colon === -1 ? line : line.slice(0, colon);
    const value = colon === -1 ? "" : line.slice(colon + 1).replace(/^ /, "");
    if (field === "id") id = value;
    else if (field === "event") event = value;
    else if (field === "data") data.push(value);
  }
  if (data.length === 0) return null;
  return { id, event, data: data.join("\n") };
}
