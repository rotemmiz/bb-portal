import { MIN_BASELINE_RUNS } from "@/components/TestInsights/constants";
import {
  classify,
  extractTimingBreakdown,
  median,
  type TimingBreakdown,
  unusualRunsCount,
} from "@/components/TestInsights/insights";
import type {
  InvocationTestResultDetailsFragment,
  TestShardHistoryQuery,
  TestTargetHistoryQuery,
} from "@/graphql/__generated__/graphql";

export type HistoryPoint = TestTargetHistoryQuery["testTargetHistory"][number];
export type ShardPoint = TestShardHistoryQuery["testShardHistory"][number];
export type TestResult = InvocationTestResultDetailsFragment;

/** Number of earlier runs the usual duration is the median of. */
export const USUAL_RUNS = 20;

/** Statuses that count as a failed run (FLAKY and NO_STATUS do not). */
export const FAILING_STATUSES = new Set([
  "FAILED",
  "TIMEOUT",
  "INCOMPLETE",
  "REMOTE_FAILURE",
  "FAILED_TO_BUILD",
  "TOOL_HALTED_BEFORE_TESTING",
]);

const time = (iso: string) => new Date(iso).getTime();

const comparable = (
  p: HistoryPoint,
): p is HistoryPoint & { durationMs: number } =>
  !p.cached && p.status !== "" && p.durationMs != null;

export interface Usual {
  /** Median execution time, or null without enough earlier runs. */
  medianMs: number | null;
  /** Earlier uncached runs the median is taken over. */
  runCount: number;
  /** Their durations, newest first. */
  recentMs: number[];
}

/**
 * The usual duration of a run started at `thisStartMs`: the median of the
 * newest USUAL_RUNS uncached runs with a status that started before it.
 */
export function usualDuration(
  points: readonly HistoryPoint[],
  thisStartMs: number,
): Usual {
  const earlier = points
    .filter(comparable)
    .filter((p) => time(p.startedAt) < thisStartMs)
    .sort((a, b) => time(b.startedAt) - time(a.startedAt))
    .slice(0, USUAL_RUNS);
  const recentMs = earlier.map((p) => p.durationMs);
  const runCount = recentMs.length;
  if (runCount < MIN_BASELINE_RUNS) {
    return { medianMs: null, runCount, recentMs };
  }
  return { medianMs: median(recentMs), runCount, recentMs };
}

/**
 * How many of the runs behind `usual` were as far off as this run, by the
 * same rule, so that a single slow or fast run can be told apart from the
 * test's normal variation. Null unless this run is slower or faster than
 * usual.
 */
export function unusualRunsText(
  durationMs: number | null,
  usual: Usual,
): string | null {
  const change = classify(durationMs, usual, false);
  if (durationMs === null || (change !== "slower" && change !== "faster")) {
    return null;
  }
  const count = unusualRunsCount(durationMs, usual.recentMs, change);
  if (!count) return null;
  return count.k === 0
    ? `none of its ${count.n} recent runs were this far off`
    : `${count.k} of ${count.n} recent runs were this far off`;
}

export interface HistoryStats {
  runs: number;
  cached: number;
  /** Uncached runs with a status: the denominator of both rates. */
  decided: number;
  flaky: number;
  failed: number;
}

export function historyStats(points: readonly HistoryPoint[]): HistoryStats {
  const stats = {
    runs: points.length,
    cached: 0,
    decided: 0,
    flaky: 0,
    failed: 0,
  };
  for (const p of points) {
    if (p.cached) {
      stats.cached++;
      continue;
    }
    if (p.status === "") continue;
    stats.decided++;
    if (p.status === "FLAKY") stats.flaky++;
    else if (FAILING_STATUSES.has(p.status)) stats.failed++;
  }
  return stats;
}

export interface Attempt {
  id: string;
  run: number;
  shard: number;
  attempt: number;
  status: string;
  durationMs: number | null;
  breakdown: TimingBreakdown | null;
  result: TestResult;
}

/** This run's attempts ordered by shard, run and attempt. */
export function toAttempts(results: readonly TestResult[]): Attempt[] {
  return results
    .map((r) => ({
      id: r.id,
      run: r.run,
      shard: r.shard,
      attempt: r.attempt,
      status: r.status ?? "",
      durationMs: r.testAttemptDurationInMs ?? null,
      breakdown: extractTimingBreakdown(r.timingBreakdown),
      result: r,
    }))
    .sort(
      (a, b) => a.shard - b.shard || a.run - b.run || a.attempt - b.attempt,
    );
}

/** The attempt the log viewer opens with: the first that did not pass. */
export function defaultAttempt(
  attempts: readonly Attempt[],
): Attempt | undefined {
  return attempts.find((a) => a.status !== "PASSED") ?? attempts[0];
}

export function attemptLabel(a: Attempt, runs: number): string {
  const run = runs > 1 ? `run ${a.run} · ` : "";
  return `shard ${a.shard} · ${run}attempt ${a.attempt}`;
}

/** Quartiles for a boxplot: [min, Q1, median, Q3, max] of sorted values. */
export function quartiles(sorted: readonly number[]): number[] | null {
  if (sorted.length === 0) return null;
  const at = (f: number) => {
    const pos = (sorted.length - 1) * f;
    const lo = Math.floor(pos);
    const hi = Math.ceil(pos);
    return sorted[lo] + (sorted[hi] - sorted[lo]) * (pos - lo);
  };
  return [sorted[0], at(0.25), at(0.5), at(0.75), sorted[sorted.length - 1]];
}

/** PASSED attempt durations per shard, each list sorted ascending. */
export function passedByShard(
  points: readonly ShardPoint[],
): Map<number, number[]> {
  const byShard = new Map<number, number[]>();
  for (const p of points) {
    if (p.status !== "PASSED") continue;
    const list = byShard.get(p.shard);
    if (list) list.push(p.durationMs);
    else byShard.set(p.shard, [p.durationMs]);
  }
  for (const list of byShard.values()) list.sort((a, b) => a - b);
  return byShard;
}
