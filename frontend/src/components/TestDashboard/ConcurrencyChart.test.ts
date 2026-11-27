import { describe, expect, it } from "vitest";
import { binConcurrency } from "@/components/TestInsights/insights";
import {
  binSecondsFor,
  chartWindow,
  concurrencySeries,
  formatElapsed,
  MAX_BINS_LONG,
} from "./ConcurrencyChart";

describe("binSecondsFor", () => {
  it("uses 1 s bins for a build of a few seconds", () => {
    expect(binSecondsFor(0)).toBe(1);
    expect(binSecondsFor(10)).toBe(1);
  });
  it("grows the bin with the span", () => {
    expect(binSecondsFor(300)).toBe(5);
    expect(binSecondsFor(900)).toBe(10);
  });
  it("keeps 15 s bins up to half an hour", () => {
    expect(binSecondsFor(1800)).toBe(15);
  });
  it("bounds the number of bins for long spans", () => {
    for (const span of [3600, 3 * 3600, 24 * 3600, 265 * 3600]) {
      const bin = binSecondsFor(span);
      expect(bin).toBeGreaterThanOrEqual(15);
      expect(bin % 15).toBe(0);
      expect(span / bin).toBeLessThanOrEqual(MAX_BINS_LONG);
    }
    expect(binSecondsFor(24 * 3600)).toBe(360);
  });
});

describe("concurrencySeries", () => {
  it("closes the last bin so a single bin is still drawn", () => {
    const s = concurrencySeries([{ t: 0, running: 26, completed: 26 }], 1);
    expect(s.running).toEqual([
      [0, 26],
      [1, 26],
    ]);
    expect(s.completed).toEqual([
      [0, 26],
      [1, 26],
    ]);
  });

  it("keeps every bin and appends one closing point", () => {
    const s = concurrencySeries(
      [
        { t: 0, running: 2, completed: 0 },
        { t: 15, running: 1, completed: 1 },
      ],
      15,
    );
    expect(s.running).toEqual([
      [0, 2],
      [15, 1],
      [30, 1],
    ]);
    expect(s.completed.at(-1)).toEqual([30, 1]);
  });

  it("is empty without bins", () => {
    expect(concurrencySeries([], 15)).toEqual({ running: [], completed: [] });
  });
});

describe("formatElapsed", () => {
  it("labels in seconds when the span is under a few minutes", () => {
    expect(formatElapsed(0, 10)).toBe("0s");
    expect(formatElapsed(7.5, 10)).toBe("8s");
    expect(formatElapsed(150, 170)).toBe("150s");
  });
  it("labels in minutes for longer spans", () => {
    expect(formatElapsed(60, 3600)).toBe("1m");
    expect(formatElapsed(900, 3600)).toBe("15m");
  });
  it("labels in hours for spans of several hours", () => {
    expect(formatElapsed(5400, 24 * 3600)).toBe("1.5h");
    expect(formatElapsed(36000, 24 * 3600)).toBe("10h");
  });
});

const iso = (ms: number) => new Date(ms).toISOString();
const T0 = Date.parse("2026-01-10T12:00:00Z");
const row = (
  startSec: number,
  stopSec: number | null,
  cached = false,
  durationSec: number | null = null,
): {
  firstStartTime: string;
  lastStopTime: string | null;
  cached: boolean;
  durationMs: number | null;
} => ({
  firstStartTime: iso(T0 + startSec * 1000),
  lastStopTime: stopSec === null ? null : iso(T0 + stopSec * 1000),
  cached,
  durationMs: durationSec === null ? null : durationSec * 1000,
});

// A partly cached sharded test: not cached as a whole, but its first start
// is a cached shard's original start, three days earlier. The shards that
// ran took 30 s and stopped at 100 s.
const partlyCached = (durationSec: number | null = 30) =>
  row(-3 * 86400, 100, false, durationSec);

describe("chartWindow", () => {
  it("ignores the original start of cached results", () => {
    // A cached result reports when it first ran, days before this build.
    const rows = [row(-3 * 86400, -3 * 86400 + 60, true), row(10, 130)];
    const w = chartWindow(rows, iso(T0));
    expect(w.origin).toBe(T0);
    expect(w.spanSec).toBe(130);
    expect(w.binSec).toBe(2);

    const bins = binConcurrency(w.rows, w.origin, w.binSec);
    expect(bins.length).toBeLessThanOrEqual(66);
    // The cached result counts as completed from the start.
    expect(bins[0]).toMatchObject({ t: 0, running: 0, completed: 1 });
    expect(bins.at(-1)).toMatchObject({ completed: 2 });
  });

  it("starts at the earliest uncached start without an invocation start", () => {
    const rows = [row(-86400, -86000, true), row(30, 90), row(20, null)];
    const w = chartWindow(rows, null);
    expect(w.origin).toBe(T0 + 20_000);
    expect(w.spanSec).toBe(70);
  });

  it("keeps the number of bins bounded for a day-long build", () => {
    const rows = [row(-10 * 86400, -10 * 86400 + 5, true), row(0, 86400)];
    const w = chartWindow(rows, iso(T0));
    expect(w.spanSec).toBe(86400);
    const bins = binConcurrency(w.rows, w.origin, w.binSec);
    expect(bins.length).toBeLessThanOrEqual(MAX_BINS_LONG + 1);
    expect(bins[0]).toMatchObject({ running: 1, completed: 1 });
    expect(bins.at(-1)).toMatchObject({ running: 0, completed: 2 });
  });

  it("counts a partly cached test as running only for its own duration", () => {
    const w = chartWindow([partlyCached(), row(0, 10)], iso(T0));
    expect(w.origin).toBe(T0);
    expect(w.spanSec).toBe(100);
    const bins = binConcurrency(w.rows, w.origin, w.binSec);
    expect(bins[0]).toMatchObject({ t: 0, running: 1 });
    expect(bins.find((b) => b.t === 50)).toMatchObject({ running: 0 });
    expect(bins.find((b) => b.t === 80)).toMatchObject({ running: 1 });
  });

  it("does not start at a partly cached test's old start", () => {
    const w = chartWindow([partlyCached(), row(10, 130)], null);
    expect(w.origin).toBe(T0 + 10_000);
    expect(w.spanSec).toBe(120);
  });

  it("ignores starts a day before the first stop without a duration", () => {
    const w = chartWindow([partlyCached(null), row(10, 130)], null);
    expect(w.origin).toBe(T0 + 10_000);
    expect(w.spanSec).toBe(120);
    const bins = binConcurrency(w.rows, w.origin, w.binSec);
    expect(bins.at(-1)).toMatchObject({ completed: 2 });
  });

  it("has an empty span with only cached results", () => {
    const w = chartWindow([row(-86400, -86000, true)], iso(T0));
    expect(w.origin).toBe(T0);
    expect(w.spanSec).toBe(0);
    expect(binConcurrency(w.rows, w.origin, w.binSec)).toHaveLength(1);
  });
});
