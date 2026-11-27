import { expect, test } from "vitest";
import {
  defaultAttempt,
  type HistoryPoint,
  historyStats,
  passedByShard,
  quartiles,
  toAttempts,
  USUAL_RUNS,
  unusualRunsText,
  usualDuration,
} from "./detail";

const DAY = 86_400_000;
const T0 = Date.parse("2026-01-01T00:00:00Z");

function point(
  day: number,
  durationMs: number | null,
  { status = "PASSED", cached = false } = {},
): HistoryPoint {
  return {
    invocationID: `inv-${day}`,
    testSummaryID: `ts-${day}`,
    startedAt: new Date(T0 + day * DAY).toISOString(),
    username: null,
    status,
    durationMs,
    cached,
    shardCount: 0,
    attemptCount: 1,
  };
}

test("usual uses earlier uncached runs with a status only", () => {
  const points = [
    point(9, 1_000_000), // later than this run
    point(5, 999_000, { cached: true }),
    point(4, 999_000, { status: "" }),
    point(3, 30_000),
    point(2, 10_000),
    point(1, 20_000),
  ];
  expect(usualDuration(points, T0 + 6 * DAY)).toEqual({
    medianMs: 20_000,
    runCount: 3,
    recentMs: [30_000, 10_000, 20_000],
  });
});

test("usual needs enough earlier runs", () => {
  const points = [point(2, 10_000), point(1, 20_000)];
  expect(usualDuration(points, T0 + 6 * DAY)).toEqual({
    medianMs: null,
    runCount: 2,
    recentMs: [10_000, 20_000],
  });
});

test("usual takes the newest earlier runs", () => {
  // 20 recent runs of 10 s, then 10 old runs of 100 s.
  const points = [
    ...Array.from({ length: USUAL_RUNS }, (_, i) => point(100 - i, 10_000)),
    ...Array.from({ length: 10 }, (_, i) => point(50 - i, 100_000)),
  ];
  expect(usualDuration(points, T0 + 200 * DAY)).toMatchObject({
    medianMs: 10_000,
    runCount: USUAL_RUNS,
  });
  expect(usualDuration(points, T0 + 200 * DAY).recentMs).toEqual(
    Array(USUAL_RUNS).fill(10_000),
  );
});

test("says how many recent runs were as far off as this one", () => {
  const usual = (recentMs: number[]) => ({
    medianMs: 10_000,
    runCount: recentMs.length,
    recentMs,
  });
  // 30 s is slower than the median of the other three (10 s).
  expect(unusualRunsText(90_000, usual([10_000, 10_000, 10_000, 30_000]))).toBe(
    "1 of 4 recent runs were this far off",
  );
  expect(unusualRunsText(90_000, usual([10_000, 10_000, 10_000]))).toBe(
    "none of its 3 recent runs were this far off",
  );
  // Not unusual, or nothing to compare with: nothing to say.
  expect(unusualRunsText(11_000, usual([10_000, 10_000, 10_000]))).toBeNull();
  expect(unusualRunsText(90_000, usual([10_000, 10_000]))).toBeNull();
  expect(unusualRunsText(null, usual([10_000, 10_000, 10_000]))).toBeNull();
});

test("history stats count flaky and failed runs among decided runs", () => {
  const stats = historyStats([
    point(1, 1, { status: "FLAKY" }),
    point(2, 1, { status: "TIMEOUT" }),
    point(3, 1, { status: "FAILED" }),
    point(4, 1, { status: "PASSED" }),
    point(5, 1, { status: "" }),
    point(6, 1, { status: "FLAKY", cached: true }),
  ]);
  expect(stats).toEqual({
    runs: 6,
    cached: 1,
    decided: 4,
    flaky: 1,
    failed: 2,
  });
});

test("quartiles interpolate between sorted values", () => {
  expect(quartiles([])).toBeNull();
  expect(quartiles([5])).toEqual([5, 5, 5, 5, 5]);
  expect(quartiles([1, 2, 3, 4])).toEqual([1, 1.75, 2.5, 3.25, 4]);
});

test("passedByShard keeps PASSED attempts sorted per shard", () => {
  const byShard = passedByShard([
    { shard: 1, attempt: 1, status: "PASSED", durationMs: 30 },
    { shard: 1, attempt: 1, status: "TIMEOUT", durationMs: 300 },
    { shard: 1, attempt: 2, status: "PASSED", durationMs: 10 },
    { shard: 2, attempt: 1, status: "PASSED", durationMs: 20 },
  ]);
  expect([...byShard.entries()]).toEqual([
    [1, [10, 30]],
    [2, [20]],
  ]);
});

test("the default attempt is the first one that did not pass", () => {
  const result = (id: string, shard: number, attempt: number, status: string) =>
    ({
      id,
      run: 1,
      shard,
      attempt,
      status,
      testAttemptDurationInMs: 1,
      timingBreakdown: null,
    }) as Parameters<typeof toAttempts>[0][number];
  const passing = toAttempts([
    result("b", 2, 1, "PASSED"),
    result("a", 1, 1, "PASSED"),
  ]);
  expect(defaultAttempt(passing)?.id).toBe("a");
  const failing = toAttempts([
    result("c", 3, 1, "FAILED"),
    result("b", 2, 2, "PASSED"),
    result("a", 2, 1, "FAILED"),
  ]);
  expect(defaultAttempt(failing)?.id).toBe("a");
  expect(defaultAttempt([])).toBeUndefined();
});
