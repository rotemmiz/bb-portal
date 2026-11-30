import type { EChartsOption } from "@/components/charts/EChart";
import { STATUS_COLORS } from "@/components/TestInsights/constants";
import { TestRunOutcome } from "@/graphql/__generated__/graphql";
import { formatDay } from "./format";
import type { DailyPoint, TestRun } from "./queries";

const DAY_MS = 24 * 60 * 60 * 1000;

/** A cross, for runs with a crash. */
const CROSS =
  "path://M0,2 L2,0 L5,3 L8,0 L10,2 L7,5 L10,8 L8,10 L5,7 L2,10 L0,8 L3,5 Z";
/** A triangle, for runs with a timeout. */
const TRIANGLE = "triangle";

/** What each outcome is called in the tooltip. */
export const OUTCOME_NAMES: Record<TestRunOutcome, string> = {
  [TestRunOutcome.Passed]: "Passed",
  [TestRunOutcome.PassedOnRetry]: "Failed, passed on retry",
  [TestRunOutcome.PassedAfterCrash]: "Crashed, passed on retry",
  [TestRunOutcome.Failed]: "Failed",
  [TestRunOutcome.Crashed]: "Crashed",
  [TestRunOutcome.TimedOut]: "Timed out",
  [TestRunOutcome.NotRun]: "Did not run",
};

/** The series of the chart, each with the outcomes it shows. */
const SERIES: { name: string; color: string; outcomes: TestRunOutcome[] }[] = [
  {
    name: "Passed",
    color: STATUS_COLORS.PASSED,
    outcomes: [TestRunOutcome.Passed],
  },
  {
    name: "Flaky",
    color: STATUS_COLORS.FLAKY,
    outcomes: [TestRunOutcome.PassedOnRetry, TestRunOutcome.PassedAfterCrash],
  },
  {
    name: "Failed",
    color: STATUS_COLORS.FAILED,
    outcomes: [TestRunOutcome.Failed],
  },
  {
    name: "Crashed or timed out",
    color: STATUS_COLORS.CRASHED,
    outcomes: [TestRunOutcome.Crashed, TestRunOutcome.TimedOut],
  },
  {
    name: "Did not run",
    color: STATUS_COLORS.NO_RESULT,
    outcomes: [TestRunOutcome.NotRun],
  },
];

type Attempt = TestRun["attempts"][number];

/** As on the server: a timeout, or an exit code other than 0 or 1. */
export const crashed = (a: Attempt) =>
  a.status === "TIMEOUT" || (a.exitCode !== 0 && a.exitCode !== 1);

/**
 * The symbol of a run: a triangle if it, or else any of its attempts, timed
 * out, a cross if it, or else any of its attempts, crashed, otherwise a
 * circle.
 */
export function runSymbol(run: TestRun): string {
  if (run.outcome === TestRunOutcome.TimedOut) return TRIANGLE;
  if (run.outcome === TestRunOutcome.Crashed) return CROSS;
  const failed = run.attempts.filter((a) => a.status !== "PASSED");
  if (failed.some((a) => a.status === "TIMEOUT")) return TRIANGLE;
  if (failed.some(crashed)) return CROSS;
  return "circle";
}

/** A point of a run: [start (ms), duration (s), invocation ID, run index]. */
export type RunPoint = [number, number, string, number];

export const seconds = (ms: number) => Math.round(ms / 100) / 10;

/** At most this many attempts are listed in the tooltip of a run. */
const MAX_TOOLTIP_ATTEMPTS = 8;

export function attemptLine(a: Attempt, sharded: boolean): string {
  const where = [
    sharded && `shard ${a.shard}`,
    a.run > 1 && `run ${a.run}`,
    `attempt ${a.attempt}`,
  ]
    .filter(Boolean)
    .join(", ");
  const exit =
    a.status !== "PASSED" && a.exitCode !== 0 ? ` (exit ${a.exitCode})` : "";
  return `${where.charAt(0).toUpperCase()}${where.slice(1)}: ${a.status.toLowerCase()}${exit}, ${seconds(a.durationMs)} s`;
}

/** The tooltip of a run, as HTML. */
export function runTooltip(run: TestRun): string {
  const start = new Date(run.startedAt).toISOString();
  const lines = [
    `${formatDay(start)} ${start.slice(11, 16)} UTC`,
    `<b>${OUTCOME_NAMES[run.outcome]}</b>${run.outcome === TestRunOutcome.NotRun ? "" : `, ${seconds(run.durationMs)} s`}`,
  ];
  if (run.attempts.length > 1) {
    const sharded = run.attempts.some((a) => a.shard > 1);
    lines.push(
      ...run.attempts
        .slice(0, MAX_TOOLTIP_ATTEMPTS)
        .map((a) => attemptLine(a, sharded)),
    );
    if (run.attempts.length > MAX_TOOLTIP_ATTEMPTS) {
      lines.push(`and ${run.attempts.length - MAX_TOOLTIP_ATTEMPTS} more`);
    }
  }
  lines.push("Click to open the build");
  return lines.join("<br/>");
}

/**
 * One point per run over the window: when it started, how long it took and
 * what happened, with the daily median duration as a line. Days are UTC,
 * as in the rollups. windowDays days up to and including the day of now
 * are shown, so days without runs show as gaps.
 */
export function runsChartOption(
  runs: TestRun[],
  daily: DailyPoint[],
  windowDays: number,
  now: Date,
): EChartsOption {
  const today = Date.UTC(
    now.getUTCFullYear(),
    now.getUTCMonth(),
    now.getUTCDate(),
  );
  return {
    grid: { left: 56, right: 24, top: 40, bottom: 32 },
    legend: { top: 0 },
    tooltip: {
      trigger: "item",
      formatter: (p: unknown) => {
        const { value } = p as { value: RunPoint | [number, number] };
        if (value.length === 2) {
          const day = formatDay(new Date(value[0]).toISOString());
          return `${day}<br/>Median ${value[1]} s`;
        }
        return runTooltip(runs[value[3]]);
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
      ...SERIES.map((s) => ({
        name: s.name,
        type: "scatter",
        symbolSize: 9,
        itemStyle: { color: s.color, opacity: 0.85 },
        cursor: "pointer",
        data: runs.flatMap((r, i) =>
          s.outcomes.includes(r.outcome)
            ? [
                {
                  value: [
                    new Date(r.startedAt).getTime(),
                    seconds(r.durationMs),
                    r.invocationId,
                    i,
                  ] as RunPoint,
                  symbol: runSymbol(r),
                  symbolSize: runSymbol(r) === CROSS ? 11 : 9,
                },
              ]
            : [],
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

/** The invocation of a clicked run, if a run was clicked. */
export function clickedInvocation(p: unknown): string | undefined {
  const { seriesType, value } = p as { seriesType?: string; value?: unknown };
  if (seriesType !== "scatter" || !Array.isArray(value)) return undefined;
  const id = value[2];
  return typeof id === "string" ? id : undefined;
}
