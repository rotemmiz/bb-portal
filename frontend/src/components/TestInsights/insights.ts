import { MIN_ABS_DELTA_MS, MIN_BASELINE_RUNS, SLOWER_RATIO } from "./constants";

export type Change = "slower" | "faster" | "same" | "none";

/** A direction a run can be unusual in. */
export type Direction = "slower" | "faster";

/** Whether a run of `durationMs` is slower than usual vs `medianMs`. */
export function isSlowerThan(durationMs: number, medianMs: number): boolean {
  return (
    medianMs > 0 &&
    durationMs / medianMs > SLOWER_RATIO &&
    durationMs - medianMs > MIN_ABS_DELTA_MS
  );
}

/** Whether a run of `durationMs` is faster than usual vs `medianMs`. */
export function isFasterThan(durationMs: number, medianMs: number): boolean {
  return (
    medianMs > 0 &&
    durationMs / medianMs < 1 / SLOWER_RATIO &&
    medianMs - durationMs > MIN_ABS_DELTA_MS
  );
}

const isOff = (direction: Direction) =>
  direction === "slower" ? isSlowerThan : isFasterThan;

export function classify(
  durationMs: number | null,
  baseline: { medianMs: number | null; runCount: number } | undefined,
  cached: boolean,
): Change {
  if (
    cached ||
    durationMs === null ||
    !baseline ||
    baseline.medianMs === null ||
    baseline.medianMs <= 0 ||
    baseline.runCount < MIN_BASELINE_RUNS
  ) {
    return "none";
  }
  if (isSlowerThan(durationMs, baseline.medianMs)) return "slower";
  if (isFasterThan(durationMs, baseline.medianMs)) return "faster";
  return "same";
}

/**
 * How many of a test's baseline runs were off in `direction` by the same
 * rule as `classify`, each judged against the median of the others
 * (leave-one-out). Null with fewer than MIN_BASELINE_RUNS runs.
 */
function countOff(
  recentMs: readonly number[],
  direction: Direction,
): { k: number; n: number } | null {
  const n = recentMs.length;
  if (n < MIN_BASELINE_RUNS) return null;
  const off = isOff(direction);
  const sorted = [...recentMs].sort((a, b) => a - b);
  // The median of the n − 1 runs other than sorted[j], without re-sorting.
  const other = (j: number, i: number) => sorted[i < j ? i : i + 1];
  const mid = Math.floor((n - 1) / 2);
  let k = 0;
  for (let j = 0; j < n; j++) {
    const m =
      (n - 1) % 2 ? other(j, mid) : (other(j, mid - 1) + other(j, mid)) / 2;
    if (off(sorted[j], m)) k++;
  }
  return { k, n };
}

/**
 * The chance that a single run of a test is flagged `direction` from
 * normal variation alone: the leave-one-out share of its baseline runs
 * the rule flags. Summed over flagged tests it is the number of flags to
 * expect without any real change. Null with too few runs.
 */
export function noiseProbability(
  recentMs: readonly number[],
  direction: Direction,
): number | null {
  const c = countOff(recentMs, direction);
  return c ? c.k / c.n : null;
}

/**
 * How many of the baseline runs were as far off as this run, which is off
 * in `direction` vs their median. Null when this run is not off in that
 * direction or there are too few runs.
 */
export function unusualRunsCount(
  durationMs: number,
  recentMs: readonly number[],
  direction: Direction,
): { k: number; n: number } | null {
  const m = median(recentMs);
  if (recentMs.length < MIN_BASELINE_RUNS || m === null) return null;
  if (!isOff(direction)(durationMs, m)) return null;
  return countOff(recentMs, direction);
}

/**
 * How unusual a run is for its test: (duration − median) divided by the
 * spread of the baseline runs, 1.4826 · MAD (the standard deviation for
 * normal data), floored at 5 % of the median so that very stable tests do
 * not get huge scores for small changes. Null without a usable baseline.
 */
export function robustZ(
  durationMs: number,
  recentMs: readonly number[],
): number | null {
  if (recentMs.length < MIN_BASELINE_RUNS) return null;
  const m = median(recentMs);
  if (m === null || m <= 0) return null;
  const mad = median(recentMs.map((x) => Math.abs(x - m))) ?? 0;
  return (durationMs - m) / Math.max(1.4826 * mad, 0.05 * m);
}

/** (duration - median) / median, or null when not computable. */
export function deltaRatio(
  durationMs: number | null,
  medianMs: number | null,
): number | null {
  if (durationMs === null || medianMs === null || medianMs <= 0) return null;
  return (durationMs - medianMs) / medianMs;
}

export function formatDelta(ratio: number | null): string {
  if (ratio === null || !Number.isFinite(ratio)) return "—";
  if (ratio >= 1) return `${(ratio + 1).toFixed(1)}×`;
  const pct = Math.round(ratio * 100);
  return `${pct >= 0 ? "+" : ""}${pct}%`;
}

export type StatusBucket =
  | "passed"
  | "flaky"
  | "failed"
  | "cached"
  | "running"
  | "noResult";

export function statusBucket(
  status: string,
  cached: boolean,
  complete: boolean,
): StatusBucket {
  if (cached) return "cached";
  switch (status) {
    case "PASSED":
      return "passed";
    case "FLAKY":
      return "flaky";
    case "FAILED":
    case "TIMEOUT":
      return "failed";
    default:
      return complete ? "noResult" : "running";
  }
}

export function binConcurrency(
  rows: { start: number | null; stop: number | null; cached: boolean }[],
  originMs: number,
  binSec: number,
): { t: number; running: number; completed: number }[] {
  if (!Number.isFinite(binSec) || binSec <= 0) return [];
  const binMs = binSec * 1000;
  // A row with a start but no stop is still running; it spans every bin
  // from its start and is never counted as completed.
  const intervals = rows.map((r) => {
    if (r.cached) return { start: null, stop: originMs, open: false };
    return {
      start: r.start,
      stop: r.stop,
      open: r.start !== null && r.stop === null,
    };
  });
  const maxEnd = intervals.reduce(
    (acc, i) => Math.max(acc, i.stop ?? i.start ?? originMs),
    originMs,
  );
  const binCount = Math.max(0, Math.floor((maxEnd - originMs) / binMs)) + 1;
  const out: { t: number; running: number; completed: number }[] = [];
  for (let b = 0; b < binCount; b++) {
    const binStart = originMs + b * binMs;
    const binEnd = binStart + binMs;
    let running = 0;
    let completed = 0;
    for (const i of intervals) {
      if (i.start !== null && i.start < binEnd) {
        if (i.open) running++;
        else if (i.stop !== null && i.stop > binStart) running++;
      }
      if (i.stop !== null && i.stop < binEnd) completed++;
    }
    out.push({ t: b * binSec, running, completed });
  }
  return out;
}

export type TimingBreakdown = Record<
  | "queue"
  | "fetch"
  | "setup"
  | "execution"
  | "processOutputs"
  | "upload"
  | "network",
  number
>;

const TIMING_KEYS: Record<string, keyof TimingBreakdown> = {
  queueTime: "queue",
  fetchTime: "fetch",
  setupTime: "setup",
  executionWallTime: "execution",
  processOutputsTime: "processOutputs",
  uploadTime: "upload",
  networkTime: "network",
};

export function extractTimingBreakdown(tb: unknown): TimingBreakdown | null {
  let value = tb;
  if (typeof value === "string") {
    try {
      value = JSON.parse(value);
    } catch {
      return null;
    }
  }
  if (typeof value !== "object" || value === null) return null;
  const out: TimingBreakdown = {
    queue: 0,
    fetch: 0,
    setup: 0,
    execution: 0,
    processOutputs: 0,
    upload: 0,
    network: 0,
  };
  const children = (value as { Children?: unknown }).Children;
  if (Array.isArray(children)) {
    for (const c of children) {
      if (typeof c !== "object" || c === null) continue;
      const { Name, DurationMillis } = c as {
        Name?: unknown;
        DurationMillis?: unknown;
      };
      if (typeof Name !== "string" || typeof DurationMillis !== "number") {
        continue;
      }
      const key = TIMING_KEYS[Name];
      if (key) out[key] = DurationMillis;
    }
  }
  return out;
}

export function median(values: readonly number[]): number | null {
  if (values.length === 0) return null;
  const s = [...values].sort((a, b) => a - b);
  const mid = Math.floor(s.length / 2);
  return s.length % 2 ? s[mid] : (s[mid - 1] + s[mid]) / 2;
}

export function formatDurationMs(ms: number | null): string {
  if (ms === null) return "—";
  if (ms < 100) return `${Math.round(ms)}ms`;
  const sec = ms / 1000;
  if (sec < 10) return `${sec.toFixed(1)}s`;
  if (sec < 60) return `${Math.round(sec)}s`;
  const totalSec = Math.round(sec);
  if (totalSec < 3600) {
    const m = Math.floor(totalSec / 60);
    return `${m}m ${String(totalSec % 60).padStart(2, "0")}s`;
  }
  const h = Math.floor(totalSec / 3600);
  return `${h}h ${Math.floor((totalSec % 3600) / 60)}m`;
}

/** A count with thousands separators, e.g. 2,176. */
export const formatCount = (n: number) => n.toLocaleString("en-US");

/** Escapes text for HTML, e.g. in chart tooltips. */
export const escapeHtml = (s: string) =>
  s.replace(
    /[&<>"']/g,
    (c) =>
      ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[
        c
      ] ?? c,
  );
