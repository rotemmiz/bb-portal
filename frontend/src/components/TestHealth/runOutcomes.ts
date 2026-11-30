import type { EChartsOption } from "@/components/charts/EChart";
import { STATUS_COLORS } from "@/components/TestInsights/constants";
import { TestRunOutcome } from "@/graphql/__generated__/graphql";
import { formatDay } from "./format";
import type { TestRun } from "./queries";
import { attemptLine, crashed, OUTCOME_NAMES } from "./runsChart";

const DAY_MS = 24 * 60 * 60 * 1000;

export type GroupKey = "passed" | "flaky" | "failed" | "crashed" | "notRun";

/** The five groups runs are shown in, each with the outcomes it holds. */
export const GROUPS: {
  key: GroupKey;
  name: string;
  color: string;
  outcomes: TestRunOutcome[];
}[] = [
  {
    key: "passed",
    name: "Passed",
    color: STATUS_COLORS.PASSED,
    outcomes: [TestRunOutcome.Passed],
  },
  {
    key: "flaky",
    name: "Flaky",
    color: STATUS_COLORS.FLAKY,
    outcomes: [TestRunOutcome.PassedOnRetry, TestRunOutcome.PassedAfterCrash],
  },
  {
    key: "failed",
    name: "Failed",
    color: STATUS_COLORS.FAILED,
    outcomes: [TestRunOutcome.Failed],
  },
  {
    key: "crashed",
    name: "Crashed or timed out",
    color: STATUS_COLORS.CRASHED,
    outcomes: [TestRunOutcome.Crashed, TestRunOutcome.TimedOut],
  },
  {
    key: "notRun",
    name: "Did not run",
    color: STATUS_COLORS.NO_RESULT,
    outcomes: [TestRunOutcome.NotRun],
  },
];

export const groupOf = (run: TestRun) =>
  GROUPS.find((g) => g.outcomes.includes(run.outcome)) ?? GROUPS[4];

export type Mark = "crash" | "timeout" | undefined;

/**
 * Whether a run timed out or crashed: by its own outcome, or else by any of
 * its attempts that did not pass.
 */
export function runMark(run: TestRun): Mark {
  if (run.outcome === TestRunOutcome.TimedOut) return "timeout";
  if (run.outcome === TestRunOutcome.Crashed) return "crash";
  const failed = run.attempts.filter((a) => a.status !== "PASSED");
  if (failed.some((a) => a.status === "TIMEOUT")) return "timeout";
  if (failed.some(crashed)) return "crash";
  return undefined;
}

export const MARK_SYMBOLS = { crash: "✕", timeout: "▲" } as const;

/** A run as plain text lines, for a hover title. */
export function runText(run: TestRun): string {
  const start = new Date(run.startedAt).toISOString();
  const lines = [
    `${formatDay(start)} ${start.slice(11, 16)} UTC`,
    OUTCOME_NAMES[run.outcome],
  ];
  if (run.attempts.length > 1) {
    const sharded = run.attempts.some((a) => a.shard > 1);
    lines.push(...run.attempts.slice(0, 8).map((a) => attemptLine(a, sharded)));
    if (run.attempts.length > 8) {
      lines.push(`and ${run.attempts.length - 8} more`);
    }
  }
  return lines.join("\n");
}

/** The attempts of a run, in one line. */
export function attemptsSummary(run: TestRun): string {
  if (run.attempts.length === 0) return "No attempts";
  const sharded = run.attempts.some((a) => a.shard > 1);
  return run.attempts
    .map((a) => attemptLine(a, sharded).replace(/, [\d.]+ s$/, ""))
    .join("; ");
}

export const startOfDay = (t: number) => t - (((t % DAY_MS) + DAY_MS) % DAY_MS);

export interface RunDay {
  /** Start of the UTC day, in ms. */
  day: number;
  /** Oldest first. */
  runs: TestRun[];
}

/**
 * The windowDays UTC days up to and including the day of now, newest
 * first, each with its runs, so that days without runs are kept.
 */
export function runDays(
  runs: TestRun[],
  windowDays: number,
  now: Date,
): RunDay[] {
  const today = startOfDay(now.getTime());
  const days: RunDay[] = Array.from({ length: windowDays }, (_, i) => ({
    day: today - i * DAY_MS,
    runs: [],
  }));
  const byDay = new Map(days.map((d) => [d.day, d]));
  for (const run of runs) {
    byDay.get(startOfDay(new Date(run.startedAt).getTime()))?.runs.push(run);
  }
  for (const d of days) {
    d.runs.sort(
      (a, b) =>
        new Date(a.startedAt).getTime() - new Date(b.startedAt).getTime(),
    );
  }
  return days;
}

export type Counts = Record<GroupKey, number> & {
  total: number;
  crashes: number;
  timeouts: number;
};

export function countRuns(runs: TestRun[]): Counts {
  const c: Counts = {
    passed: 0,
    flaky: 0,
    failed: 0,
    crashed: 0,
    notRun: 0,
    total: runs.length,
    crashes: 0,
    timeouts: 0,
  };
  for (const run of runs) {
    c[groupOf(run).key]++;
    const mark = runMark(run);
    if (mark === "crash") c.crashes++;
    if (mark === "timeout") c.timeouts++;
  }
  return c;
}

/** Percent of the runs that ran to a result, or null without any. */
const percent = (n: number, c: Counts) => {
  const ran = c.total - c.notRun;
  return ran === 0 ? null : Math.round((1000 * n) / ran) / 10;
};

/**
 * The daily share of flaky, failed and crashed runs, out of the runs that
 * ran to a result, oldest day first. Days without runs are gaps.
 */
export function dailyRatesOption(days: RunDay[]): EChartsOption {
  const ordered = [...days].reverse();
  const counts = ordered.map((d) => countRuns(d.runs));
  const lines = GROUPS.filter((g) =>
    ["flaky", "failed", "crashed"].includes(g.key),
  );
  return {
    grid: { left: 48, right: 24, top: 40, bottom: 32 },
    legend: { top: 0 },
    tooltip: {
      trigger: "axis",
      formatter: (p: unknown) => {
        const items = p as { dataIndex: number }[];
        const i = items[0]?.dataIndex ?? 0;
        const c = counts[i];
        const ran = c.total - c.notRun;
        const head = `${formatDay(new Date(ordered[i].day).toISOString())}: ${ran} runs`;
        if (ran === 0) return head;
        return [
          head,
          ...lines.map(
            (g) => `${g.name}: ${c[g.key]} (${percent(c[g.key], c)}%)`,
          ),
          `Runs with a crash: ${c.crashes}, with a timeout: ${c.timeouts}`,
        ].join("<br/>");
      },
    },
    xAxis: {
      type: "category",
      data: ordered.map((d) => {
        const t = new Date(d.day);
        return t.toLocaleDateString("en-US", {
          month: "short",
          day: "numeric",
          timeZone: "UTC",
        });
      }),
    },
    yAxis: {
      type: "value",
      name: "% of runs",
      min: 0,
      axisLabel: { formatter: "{value}%" },
    },
    series: lines.map((g) => ({
      name: g.name,
      type: "line",
      connectNulls: false,
      symbolSize: 6,
      itemStyle: { color: g.color },
      lineStyle: { color: g.color, width: 2 },
      data: counts.map((c) => percent(c[g.key], c)),
    })),
  };
}
