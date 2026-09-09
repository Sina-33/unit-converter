import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ApiError, request, tokens } from "./client";

describe("ApiError", () => {
  it("carries status, code and request id", () => {
    const error = new ApiError(
      403,
      { code: "forbidden", message: "no", request_id: "req-1" },
      "fallback",
    );
    expect(error.status).toBe(403);
    expect(error.code).toBe("forbidden");
    expect(error.requestId).toBe("req-1");
    expect(error.isAuthError).toBe(false);
  });

  it("falls back to a generic message when the server sends none", () => {
    const error = new ApiError(500, undefined, "Request failed");
    expect(error.message).toBe("Request failed");
    expect(error.code).toBe("unknown_error");
  });

  it("flags 401 as an auth error", () => {
    expect(new ApiError(401, undefined, "x").isAuthError).toBe(true);
  });
});

describe("request", () => {
  beforeEach(() => {
    tokens.clear();
    vi.stubGlobal("fetch", vi.fn());
  });
  afterEach(() => vi.unstubAllGlobals());

  it("attaches the workspace header when one is selected", async () => {
    tokens.setWorkspace("ws-1");
    tokens.setSession({ access_token: "token-abc", refresh_token: "refresh-abc" });
    const fetchMock = fetch as unknown as ReturnType<typeof vi.fn>;
    fetchMock.mockResolvedValueOnce(
      new Response(JSON.stringify({ ok: true }), { status: 200 }),
    );

    await request("/me");

    const [, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    const headers = init.headers as Headers;
    expect(headers.get("X-Workspace-ID")).toBe("ws-1");
    expect(headers.get("Authorization")).toBe("Bearer token-abc");
  });

  it("throws ApiError with the server's error body on failure", async () => {
    const fetchMock = fetch as unknown as ReturnType<typeof vi.fn>;
    fetchMock.mockResolvedValueOnce(
      new Response(
        JSON.stringify({ error: { code: "invalid", message: "bad request" } }),
        { status: 400 },
      ),
    );

    await expect(request("/missions")).rejects.toMatchObject({
      code: "invalid",
      message: "bad request",
      status: 400,
    });
  });

  it("retries once after a refresh on 401", async () => {
    tokens.setSession({ access_token: "expired", refresh_token: "refresh-1" });
    const fetchMock = fetch as unknown as ReturnType<typeof vi.fn>;
    fetchMock
      .mockResolvedValueOnce(new Response(null, { status: 401 }))
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({ access_token: "fresh", refresh_token: "refresh-2" }),
          { status: 200 },
        ),
      )
      .mockResolvedValueOnce(new Response(JSON.stringify({ id: "u1" }), { status: 200 }));

    const result = await request<{ id: string }>("/me");
    expect(result.id).toBe("u1");
    expect(fetchMock).toHaveBeenCalledTimes(3);
    expect(tokens.accessToken).toBe("fresh");
  });
});
