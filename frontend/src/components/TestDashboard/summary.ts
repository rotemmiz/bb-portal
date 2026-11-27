import {
  type Change,
  classify,
  deltaRatio,
  noiseProbability,
  robustZ,
  type StatusBucket,
  statusBucket,
} from "@/components/TestInsights/insights";

export interface OverviewRow {
  testSummaryID: string;
  label: string;
  status: string;
  durationMs?: number | null;
  cached: boolean;
  shardCount: number;
  firstStartTime?: string | null;
  lastStopTime?: string | null;
  queueMs?: number | null;
}

export interface Baseline {
  testSummaryID: string;
  medianMs?: number | null;
  runCount: number;
  recent: { durationMs: number; status: string }[];
}

/** Whether baselines are still loading, loaded, or failed to load. */
export type BaselineState = "loading" | "ready" | "unavailable";

export interface ComparedRow {
  row: OverviewRow;
  bucket: StatusBucket;
  baseline?: Baseline;
  change: Change;
  /** (this - usual) / usual, null without a usable baseline. */
  delta: number | null;
  /**
   * How unusual this run is for the test (robust z over its baseline
   * runs), null without a usable baseline.
   */
  z: number | null;
}

export type BucketCounts = Record<StatusBucket, number>;

export interface TestSummaryStats {
  total: number;
  done: number;
  counts: BucketCounts;
  slower: number;
  faster: number;
  /**
   * Slower (faster) flags to expect from normal variation alone: the sum,
   * over tests with a usable baseline, of the share of their own baseline
   * runs that were flagged against the others. Not rounded.
   */
  expectedSlower: number;
  expectedFaster: number;
  /** Sums over tests with a usable baseline only. */
  sumThisMs: number;
  sumUsualMs: number;
  rows: ComparedRow[];
}

export function baselineOf(b: Baseline | undefined) {
  return b ? { medianMs: b.medianMs ?? null, runCount: b.runCount } : undefined;
}

export function summarizeTests(
  tests: OverviewRow[],
  baselines: Map<string, Baseline> | undefined,
  complete: boolean,
): TestSummaryStats {
  const counts: BucketCounts = {
    passed: 0,
    flaky: 0,
    failed: 0,
    cached: 0,
    running: 0,
    noResult: 0,
  };
  let slower = 0;
  let faster = 0;
  let expectedSlower = 0;
  let expectedFaster = 0;
  let sumThisMs = 0;
  let sumUsualMs = 0;
  const rows: ComparedRow[] = [];
  for (const row of tests) {
    const bucket = statusBucket(row.status, row.cached, complete);
    counts[bucket]++;
    const baseline = baselines?.get(row.testSummaryID);
    const duration = row.durationMs ?? null;
    const change = classify(duration, baselineOf(baseline), row.cached);
    let delta: number | null = null;
    let z: number | null = null;
    if (change !== "none" && baseline?.medianMs != null && duration !== null) {
      delta = deltaRatio(duration, baseline.medianMs);
      sumThisMs += duration;
      sumUsualMs += baseline.medianMs;
      const recentMs = baseline.recent.map((r) => r.durationMs);
      z = robustZ(duration, recentMs);
      expectedSlower += noiseProbability(recentMs, "slower") ?? 0;
      expectedFaster += noiseProbability(recentMs, "faster") ?? 0;
    }
    if (change === "slower") slower++;
    if (change === "faster") faster++;
    rows.push({ row, bucket, baseline, change, delta, z });
  }
  return {
    total: tests.length,
    done: tests.length - counts.running,
    counts,
    slower,
    faster,
    expectedSlower,
    expectedFaster,
    sumThisMs,
    sumUsualMs,
    rows,
  };
}

export type ChangeSegment = "slower" | "faster" | "flakyOrFailed";

export const BIGGEST_CHANGES_LIMIT = 25;

/**
 * The rows to list under an "Unusual this run" segment, most notable
 * first: slower and faster runs by how unusual they are for their test,
 * so that tests that are always noisy rank below normally stable ones.
 */
export function biggestChanges(
  rows: ComparedRow[],
  segment: ChangeSegment,
  limit = BIGGEST_CHANGES_LIMIT,
): ComparedRow[] {
  let list: ComparedRow[];
  switch (segment) {
    case "slower":
      list = rows
        .filter((r) => r.change === "slower")
        .sort((a, b) => (b.z ?? 0) - (a.z ?? 0));
      break;
    case "faster":
      list = rows
        .filter((r) => r.change === "faster")
        .sort((a, b) => (a.z ?? 0) - (b.z ?? 0));
      break;
    case "flakyOrFailed":
      list = rows
        .filter((r) => r.bucket === "failed" || r.bucket === "flaky")
        .sort(
          (a, b) =>
            Number(b.bucket === "failed") - Number(a.bucket === "failed") ||
            (b.row.durationMs ?? 0) - (a.row.durationMs ?? 0),
        );
      break;
  }
  return list.slice(0, limit);
}
