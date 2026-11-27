import { describe, expect, it } from "vitest";
import {
  type Baseline,
  biggestChanges,
  type OverviewRow,
  summarizeTests,
} from "./summary";

function row(
  id: string,
  status: string,
  durationMs: number | null,
  cached = false,
): OverviewRow {
  return {
    testSummaryID: id,
    label: `//pkg:${id}_test`,
    status,
    durationMs,
    cached,
    shardCount: 1,
  };
}

/** A baseline of `runCount` runs that all took `medianMs`. */
function baseline(id: string, medianMs: number, runCount = 5): Baseline {
  const recent = Array.from({ length: runCount }, () => ({
    durationMs: medianMs,
    status: "PASSED",
  }));
  return { testSummaryID: id, medianMs, runCount, recent };
}

function baselineOfRuns(id: string, recentMs: number[]): Baseline {
  const sorted = [...recentMs].sort((a, b) => a - b);
  return {
    testSummaryID: id,
    medianMs: sorted[Math.floor(sorted.length / 2)],
    runCount: recentMs.length,
    recent: recentMs.map((durationMs) => ({ durationMs, status: "PASSED" })),
  };
}

// Always 30 s, except this run.
const STABLE = [30_000, 30_000, 30_000, 30_000, 30_000];
// Median 30 s, but two of five runs are off either way: leave-one-out,
// 10 s and 20 s are faster than the others' 35 s median, 40 s and 50 s
// slower than the others' 25 s.
const NOISY = [10_000, 30_000, 50_000, 20_000, 40_000];

const tests = [
  row("slow", "PASSED", 90_000),
  row("slower", "PASSED", 400_000),
  row("fast", "PASSED", 10_000),
  row("same", "PASSED", 31_000),
  row("young", "PASSED", 90_000),
  row("cached", "PASSED", 90_000, true),
  row("failed", "FAILED", 1_000),
  row("flaky", "FLAKY", 2_000),
];
const baselines = new Map(
  [
    baseline("slow", 30_000),
    baseline("slower", 100_000),
    baseline("fast", 30_000),
    baseline("same", 30_000),
    baseline("young", 30_000, 2),
    baseline("cached", 30_000),
  ].map((b) => [b.testSummaryID, b]),
);

describe("summarizeTests", () => {
  const stats = summarizeTests(tests, baselines, true);

  it("counts changes only for tests with a usable baseline", () => {
    expect(stats.slower).toBe(2);
    expect(stats.faster).toBe(1);
    expect(stats.counts).toMatchObject({ cached: 1, failed: 1, flaky: 1 });
  });

  it("sums test time over compared tests only", () => {
    // slow + slower + fast + same; young (2 runs) and cached are excluded.
    expect(stats.sumThisMs).toBe(90_000 + 400_000 + 10_000 + 31_000);
    expect(stats.sumUsualMs).toBe(30_000 + 100_000 + 30_000 + 30_000);
  });

  it("has no comparisons before baselines arrive", () => {
    const early = summarizeTests(tests, undefined, false);
    expect(early.slower).toBe(0);
    expect(early.sumUsualMs).toBe(0);
  });
});

describe("biggestChanges", () => {
  const { rows } = summarizeTests(tests, baselines, true);
  const ids = (segment: Parameters<typeof biggestChanges>[1]) =>
    biggestChanges(rows, segment).map((r) => r.row.testSummaryID);

  it("ranks equally stable tests by relative change", () => {
    expect(ids("slower")).toEqual(["slower", "slow"]);
    expect(ids("faster")).toEqual(["fast"]);
  });

  it("lists failures before flaky tests", () => {
    expect(ids("flakyOrFailed")).toEqual(["failed", "flaky"]);
  });

  it("limits the list", () => {
    expect(biggestChanges(rows, "slower", 1)).toHaveLength(1);
  });
});

describe("unusual runs", () => {
  const rows = [
    row("stable-slow", "PASSED", 50_000), // 1.7×, z = 20 s / 1.5 s ≈ 13
    row("noisy-slow", "PASSED", 90_000), // 3×, z = 60 s / 14.8 s ≈ 4
    row("noisy-fast", "PASSED", 6_000),
    row("stable-fast", "PASSED", 15_000),
    row("noisy-same", "PASSED", 31_000),
    row("young", "PASSED", 90_000),
  ];
  const runs = new Map(
    [
      baselineOfRuns("stable-slow", STABLE),
      baselineOfRuns("noisy-slow", NOISY),
      baselineOfRuns("noisy-fast", NOISY),
      baselineOfRuns("stable-fast", STABLE),
      baselineOfRuns("noisy-same", NOISY),
      baselineOfRuns("young", [10_000, 50_000]),
    ].map((b) => [b.testSummaryID, b]),
  );
  const stats = summarizeTests(rows, runs, true);

  it("expects flags from the noise of every compared test", () => {
    // Three noisy tests with 2 of 5 runs off each way; stable tests and the
    // test without enough runs add nothing.
    expect(stats.slower).toBe(2);
    expect(stats.faster).toBe(2);
    expect(stats.expectedSlower).toBeCloseTo(1.2);
    expect(stats.expectedFaster).toBeCloseTo(1.2);
  });

  it("ranks by how unusual the run is for that test", () => {
    const ids = (segment: "slower" | "faster") =>
      biggestChanges(stats.rows, segment).map((r) => r.row.testSummaryID);
    expect(ids("slower")).toEqual(["stable-slow", "noisy-slow"]);
    expect(ids("faster")).toEqual(["stable-fast", "noisy-fast"]);
  });
});
