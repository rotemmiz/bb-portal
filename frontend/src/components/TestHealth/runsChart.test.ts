import { expect, test } from "vitest";
import { TestRunOutcome } from "@/graphql/__generated__/graphql";
import { DAILY, RUNS } from "./fixtures";
import {
  clickedInvocation,
  runSymbol,
  runsChartOption,
  runTooltip,
} from "./runsChart";

const DAY_MS = 24 * 60 * 60 * 1000;

type Point = { value: unknown[]; symbol: string };
type Option = {
  xAxis: { min: number; max: number };
  yAxis: unknown;
  series: { name: string; type: string; data: unknown[] }[];
};

test("spans the whole window up to the end of today, in UTC", () => {
  const now = new Date("2026-11-27T23:30:00-05:00"); // 04:30 UTC on the 28th
  const option = runsChartOption(RUNS, DAILY, 14, now) as Option;
  expect(option.xAxis.min).toBe(Date.parse("2026-11-15T00:00:00Z"));
  expect(option.xAxis.max).toBe(Date.parse("2026-11-28T00:00:00Z") + DAY_MS);
  // One axis only: seconds.
  expect(Array.isArray(option.yAxis)).toBe(false);
});

test("groups runs into five series and draws the daily median at midday", () => {
  const option = runsChartOption(
    RUNS,
    DAILY,
    14,
    new Date("2026-11-27T12:00:00Z"),
  ) as Option;
  expect(option.series.map((s) => [s.name, s.type])).toEqual([
    ["Passed", "scatter"],
    ["Flaky", "scatter"],
    ["Failed", "scatter"],
    ["Crashed or timed out", "scatter"],
    ["Did not run", "scatter"],
    ["Daily median", "line"],
  ]);
  const series = Object.fromEntries(
    option.series.map((s) => [s.name, s.data as Point[]]),
  );
  expect(series.Passed.map((p) => p.value)).toEqual([
    [Date.parse("2026-11-26T08:00:00Z"), 85, RUNS[3].invocationId, 3],
    [Date.parse("2026-11-25T11:00:00Z"), 59, RUNS[5].invocationId, 5],
  ]);
  // The flaky run crashed before passing; the timeout is a triangle.
  expect(series.Flaky.map((p) => p.symbol)).toEqual([runSymbol(RUNS[2])]);
  expect(series.Flaky[0].symbol).toMatch(/^path:/);
  expect(series["Crashed or timed out"][0].symbol).toBe("triangle");
  expect(series["Did not run"].map((p) => p.value[1])).toEqual([0]);
  expect(series["Daily median"]).toEqual([
    [Date.parse("2026-11-25T12:00:00Z"), 60],
    [Date.parse("2026-11-26T12:00:00Z"), 90],
    [Date.parse("2026-11-27T12:00:00Z"), 120],
  ]);
});

test("marks a run by its own outcome before its attempts", () => {
  const timedOutRetry = {
    ...RUNS[4],
    outcome: TestRunOutcome.Crashed,
    attempts: [
      { ...RUNS[0].attempts[0], attempt: 1 },
      { ...RUNS[2].attempts[0], attempt: 2 },
    ],
  };
  expect(runSymbol(timedOutRetry)).toMatch(/^path:/);
  expect(runSymbol(RUNS[4])).toBe("circle");
});

test("lists the attempts of a retried run in its tooltip", () => {
  const tip = runTooltip(RUNS[2]);
  expect(tip).toContain("<b>Crashed, passed on retry</b>, 95 s");
  expect(tip).toContain("Attempt 1: failed (exit 137), 30 s");
  expect(tip).toContain("Attempt 2: passed, 95 s");
  expect(runTooltip(RUNS[1])).toContain("<b>Did not run</b><br/>");
  expect(runTooltip(RUNS[3])).not.toContain("Attempt");
});

test("only run points open a build", () => {
  expect(
    clickedInvocation({ seriesType: "scatter", value: [1, 2, "inv-1", 0] }),
  ).toBe("inv-1");
  expect(clickedInvocation({ seriesType: "line", value: [1, 2] })).toBe(
    undefined,
  );
  expect(clickedInvocation({})).toBe(undefined);
});
