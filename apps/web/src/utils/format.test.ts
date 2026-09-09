import { describe, expect, it } from "vitest";

import {
  formatBytes,
  formatDuration,
  formatLatency,
  formatNumber,
  formatScore,
  truncate,
} from "./format";

describe("formatBytes", () => {
  it("renders zero and negative as 0 B", () => {
    expect(formatBytes(0, "en")).toBe("0 B");
    expect(formatBytes(-5, "en")).toBe("0 B");
  });

  it("picks the right unit", () => {
    expect(formatBytes(512, "en")).toBe("512 B");
    expect(formatBytes(2048, "en")).toBe("2 KB");
    expect(formatBytes(5 * 1024 * 1024, "en")).toBe("5 MB");
  });
});

describe("formatNumber", () => {
  it("uses locale grouping", () => {
    expect(formatNumber(1234, "en")).toBe("1,234");
  });
});

describe("formatDuration", () => {
  it("returns an em dash with no start time", () => {
    expect(formatDuration(undefined)).toBe("—");
  });

  it("formats seconds, minutes and hours", () => {
    const start = new Date("2024-01-01T00:00:00Z").toISOString();
    expect(formatDuration(start, new Date("2024-01-01T00:00:05Z").toISOString())).toBe("5s");
    expect(formatDuration(start, new Date("2024-01-01T00:02:03Z").toISOString())).toBe("2m 03s");
    expect(formatDuration(start, new Date("2024-01-01T01:04:00Z").toISOString())).toBe("1h 04m");
  });
});

describe("formatLatency", () => {
  it("switches units at 1000ms", () => {
    expect(formatLatency(250)).toBe("250 ms");
    expect(formatLatency(1500)).toBe("1.5 s");
    expect(formatLatency(undefined)).toBe("—");
  });
});

describe("formatScore", () => {
  it("defaults to three digits", () => {
    expect(formatScore(0.123456)).toBe("0.123");
    expect(formatScore(undefined)).toBe("—");
  });
});

describe("truncate", () => {
  it("leaves short text alone", () => {
    expect(truncate("hello", 10)).toBe("hello");
  });

  it("breaks on a word boundary when one is nearby", () => {
    const text = "the quick brown fox jumps over the lazy dog";
    const result = truncate(text, 20);
    expect(result.endsWith("…")).toBe(true);
    expect(result.length).toBeLessThanOrEqual(21);
  });
});
