import type { EChartsOption } from "@/components/charts/EChart";
import { STATUS_COLORS } from "@/components/TestInsights/constants";
import { TestAttemptOutcome } from "@/graphql/__generated__/graphql";
import { formatDay } from "./format";
import type { DailyPoint, TestAttempt } from "./queries";

const DAY_MS = 24 * 60 * 60 * 1000;

/** A cross, for crashed attempts. */
const CROSS =
  "path://M0,2 L2,0 L5,3 L8,0 L10,2 L7,5 L10,8 L8,10 L5,7 L2,10 L0,8 L3,5 Z";

const OUTCOMES: {
  outcome: TestAttemptOutcome;
  name: string;
  color: string;
  symbol: string;
}[] = [
  {
    outcome: TestAttemptOutcome.Passed,
    name: "Passed",
    color: STATUS_COLORS.PASSED,
    symbol: "circle",
  },
  {
    outcome: TestAttemptOutcome.Flaky,
    name: "Failed, passed on retry",
    color: STATUS_COLORS.FLAKY,
    symbol: "circle",
  },
  {
    outcome: TestAttemptOutcome.Failed,
    name: "Failed",
    color: STATUS_COLORS.FAILED,
    symbol: "circle",
  },
  {
    outcome: TestAttemptOutcome.Crashed,
    name: "Crashed",
    color: STATUS_COLORS.FAILED,
    symbol: CROSS,
  },
];

/** A point of an attempt: [start (ms), duration (s), invocation ID]. */
export type AttemptPoint = [number, number, string];

const seconds = (ms: number) => Math.round(ms / 100) / 10;

/**
 * One point per attempt over the window: when it started, how long it took
 * and what happened, with the daily median duration as a line. Days are
 * UTC, as in the rollups. windowDays days up to and including the day of
 * now are shown, so days without runs show as gaps.
 */
export function attemptsChartOption(
  attempts: TestAttempt[],
  daily: DailyPoint[],
  windowDays: number,
  now: Date,
): EChartsOption {
  const today = Date.UTC(
    now.getUTCFullYear(),
    now.getUTCMonth(),
    now.getUTCDate(),
  );
  const outcomeName = new Map(OUTCOMES.map((o) => [o.outcome, o.name]));
  return {
    grid: { left: 56, right: 24, top: 40, bottom: 32 },
    legend: { top: 0 },
    tooltip: {
      trigger: "item",
      formatter: (p: unknown) => {
        const { seriesName, value } = p as {
          seriesName: string;
          value: AttemptPoint | [number, number];
        };
        const day = formatDay(new Date(value[0]).toISOString());
        if (value.length === 2) {
          return `${day}<br/>Median ${value[1]} s`;
        }
        const time = new Date(value[0]).toISOString().slice(11, 16);
        return `${day} ${time} UTC<br/>${seriesName}, ${value[1]} s<br/>Click to open the build`;
      },
    },
    xAxis: {
      type: "time",
      min: today - (windowDays - 1) * DAY_MS,
      max: today + DAY_MS,
      minInterval: DAY_MS,
      axisLabel: { formatter: "{MMM} {d}", hideOverlap: true },
      splitLine: { show: true, lineStyle: { opacity: 0.4 } },
    },
    yAxis: {
      type: "value",
      name: "seconds",
      min: 0,
    },
    series: [
      ...OUTCOMES.map((o) => ({
        name: outcomeName.get(o.outcome),
        type: "scatter",
        symbol: o.symbol,
        symbolSize: o.symbol === "circle" ? 8 : 11,
        itemStyle: { color: o.color, opacity: 0.8 },
        cursor: "pointer",
        data: attempts
          .filter((a) => a.outcome === o.outcome)
          .map(
            (a): AttemptPoint => [
              new Date(a.startedAt).getTime(),
              seconds(a.durationMs),
              a.invocationId,
            ],
          ),
      })),
      {
        name: "Daily median",
        type: "line",
        symbol: "none",
        silent: false,
        lineStyle: { color: STATUS_COLORS.CACHED, width: 1.5 },
        itemStyle: { color: STATUS_COLORS.CACHED },
        z: 1,
        data: daily
          .filter((d) => d.medianMs != null)
          .map((d) => [
            new Date(d.day).getTime() + DAY_MS / 2,
            seconds(d.medianMs as number),
          ]),
      },
    ],
  };
}

/** The invocation of a clicked attempt, if an attempt was clicked. */
export function clickedInvocation(p: unknown): string | undefined {
  const { seriesType, value } = p as { seriesType?: string; value?: unknown };
  if (seriesType !== "scatter" || !Array.isArray(value)) return undefined;
  const id = value[2];
  return typeof id === "string" ? id : undefined;
}
