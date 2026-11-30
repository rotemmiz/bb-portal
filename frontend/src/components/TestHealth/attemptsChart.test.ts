import { expect, test } from "vitest";
import { attemptsChartOption, clickedInvocation } from "./attemptsChart";
import { ATTEMPTS, DAILY } from "./fixtures";

const DAY_MS = 24 * 60 * 60 * 1000;

type Option = {
  xAxis: { min: number; max: number };
  yAxis: unknown;
  series: { name: string; type: string; data: unknown[] }[];
};

test("spans the whole window up to the end of today, in UTC", () => {
  const now = new Date("2026-11-27T23:30:00-05:00"); // 04:30 UTC on the 28th
  const option = attemptsChartOption(ATTEMPTS, DAILY, 14, now) as Option;
  expect(option.xAxis.min).toBe(Date.parse("2026-11-15T00:00:00Z"));
  expect(option.xAxis.max).toBe(Date.parse("2026-11-28T00:00:00Z") + DAY_MS);
  // One axis only: seconds.
  expect(Array.isArray(option.yAxis)).toBe(false);
});

test("groups attempts by outcome and draws the daily median at midday", () => {
  const option = attemptsChartOption(
    ATTEMPTS,
    DAILY,
    14,
    new Date("2026-11-27T12:00:00Z"),
  ) as Option;
  expect(option.series.map((s) => [s.name, s.type])).toEqual([
    ["Passed", "scatter"],
    ["Failed, passed on retry", "scatter"],
    ["Failed", "scatter"],
    ["Crashed", "scatter"],
    ["Daily median", "line"],
  ]);
  const series = Object.fromEntries(option.series.map((s) => [s.name, s.data]));
  expect(series.Passed).toEqual([
    [Date.parse("2026-11-26T08:00:00Z"), 85, ATTEMPTS[2].invocationId],
    [Date.parse("2026-11-25T11:00:00Z"), 59, ATTEMPTS[4].invocationId],
  ]);
  expect(series["Daily median"]).toEqual([
    [Date.parse("2026-11-25T12:00:00Z"), 60],
    [Date.parse("2026-11-26T12:00:00Z"), 90],
    [Date.parse("2026-11-27T12:00:00Z"), 120],
  ]);
});

test("only attempt points open a build", () => {
  expect(
    clickedInvocation({ seriesType: "scatter", value: [1, 2, "inv-1"] }),
  ).toBe("inv-1");
  expect(clickedInvocation({ seriesType: "line", value: [1, 2] })).toBe(
    undefined,
  );
  expect(clickedInvocation({})).toBe(undefined);
});
