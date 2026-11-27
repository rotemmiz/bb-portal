import { theme } from "antd";
import type React from "react";
import { useMemo } from "react";
import { EChart, type EChartsOption } from "@/components/charts/EChart";
import { STATUS_COLORS } from "@/components/TestInsights/constants";
import { binConcurrency } from "@/components/TestInsights/insights";
import type { OverviewRow } from "./summary";

const BIN_CHOICES = [1, 2, 5, 10, 15];
const MAX_BINS = 120;
/**
 * Bins at most for spans too long for 15 s bins; their bin size grows in
 * steps of 15 s so the chart stays cheap to compute and draw.
 */
export const MAX_BINS_LONG = 240;
const LONG_BIN_STEP = 15;
/** Spans shorter than this get their axis labelled in seconds. */
const SECONDS_AXIS_MAX = 180;
/** Spans at least this long get their axis labelled in hours. */
const HOURS_AXIS_MIN = 3 * 3600;

/**
 * Bin size for a span of `spanSec`: the smallest that keeps at most MAX_BINS
 * bins, so a build of a few seconds is not collapsed into a single bin, and
 * 15 s for builds up to MAX_BINS_LONG bins of that. Longer spans get larger
 * bins, keeping at most MAX_BINS_LONG of them.
 */
export function binSecondsFor(spanSec: number): number {
  for (const b of BIN_CHOICES) {
    if (spanSec / b <= MAX_BINS) return b;
  }
  const steps = Math.ceil(spanSec / MAX_BINS_LONG / LONG_BIN_STEP);
  return Math.max(1, steps) * LONG_BIN_STEP;
}

const toMs = (t: string | null | undefined) => {
  if (!t) return null;
  const ms = Date.parse(t);
  return Number.isNaN(ms) ? null : ms;
};

interface WindowRow {
  firstStartTime?: string | null;
  lastStopTime?: string | null;
  cached: boolean;
  durationMs?: number | null;
}

/**
 * Starts this long before the earliest stop are left out of the window when
 * the invocation start is unknown and the test has no duration to bound it.
 */
const MAX_START_BEFORE_STOP_MS = 24 * 3600 * 1000;

/**
 * The time window of the chart. It starts when the invocation started, or
 * without that at the earliest start of a test that ran, and ends at the
 * latest stop (or start, while running) of a test that ran. Cached results
 * are left out: Bazel reports when they originally ran, possibly days
 * earlier; they count as completed from the start instead.
 *
 * A partly cached sharded test is not cached, but its first start can be a
 * cached shard's original start, days earlier. Its start is therefore taken
 * no earlier than its stop minus its duration, and never before the window
 * starts. Without a duration, a start more than a day before the earliest
 * stop does not move the window's start either.
 */
export function chartWindow(
  tests: WindowRow[],
  startedAt: string | null | undefined,
) {
  const rows = tests.map((t) => {
    let start = toMs(t.firstStartTime);
    const stop = toMs(t.lastStopTime);
    const duration = t.durationMs ?? null;
    if (start !== null && stop !== null && duration !== null) {
      start = Math.max(start, stop - duration);
    }
    return { start, stop, cached: t.cached };
  });
  let origin = toMs(startedAt);
  if (origin === null) {
    let firstStop: number | null = null;
    for (const r of rows) {
      if (r.cached || r.stop === null) continue;
      if (firstStop === null || r.stop < firstStop) firstStop = r.stop;
    }
    const earliest =
      firstStop === null ? null : firstStop - MAX_START_BEFORE_STOP_MS;
    for (const r of rows) {
      if (r.cached || r.start === null) continue;
      if (earliest !== null && r.start < earliest) continue;
      if (origin === null || r.start < origin) origin = r.start;
    }
  }
  origin ??= 0;
  let end = origin;
  for (const r of rows) {
    if (r.cached) continue;
    if (r.start !== null && r.start < origin) r.start = origin;
    const t = r.stop ?? r.start;
    if (t !== null && t > end) end = t;
  }
  const spanSec = (end - origin) / 1000;
  return { rows, origin, spanSec, binSec: binSecondsFor(spanSec) };
}

type Point = [number, number];

/**
 * Chart points for the bins, plus one closing point a bin after the last so
 * the last bin has a width: without it a run shorter than one bin is a single
 * point, which a line without symbols does not draw.
 */
export function concurrencySeries(
  bins: { t: number; running: number; completed: number }[],
  binSec: number,
): { running: Point[]; completed: Point[] } {
  const running: Point[] = bins.map((b) => [b.t, b.running]);
  const completed: Point[] = bins.map((b) => [b.t, b.completed]);
  const last = bins.at(-1);
  if (last) {
    running.push([last.t + binSec, last.running]);
    completed.push([last.t + binSec, last.completed]);
  }
  return { running, completed };
}

/** Elapsed-time axis label: seconds, minutes or hours depending on the span. */
export const formatElapsed = (sec: number, spanSec: number) => {
  if (spanSec < SECONDS_AXIS_MAX) return `${Math.round(sec)}s`;
  if (spanSec < HOURS_AXIS_MIN) return `${Math.round(sec / 60)}m`;
  return `${Math.round(sec / 360) / 10}h`;
};

interface Props {
  tests: OverviewRow[];
  startedAt?: string | null;
}

export const ConcurrencyChart: React.FC<Props> = ({ tests, startedAt }) => {
  const { token } = theme.useToken();
  const option = useMemo<EChartsOption>(() => {
    const { rows, origin, spanSec, binSec } = chartWindow(tests, startedAt);
    const bins = binConcurrency(rows, origin, binSec);
    const series = concurrencySeries(bins, binSec);
    const axis = {
      axisLine: { lineStyle: { color: token.colorBorder } },
      splitLine: { lineStyle: { color: token.colorBorderSecondary } },
    };
    return {
      animation: false,
      grid: { left: 50, right: 60, top: 40, bottom: 30 },
      legend: { top: 0 },
      tooltip: {
        trigger: "axis",
        valueFormatter: (v: unknown) =>
          typeof v === "number" ? Math.round(v).toLocaleString("en-US") : "—",
      },
      xAxis: {
        ...axis,
        type: "value",
        max: "dataMax",
        axisLabel: {
          formatter: (v: number) => formatElapsed(v, spanSec),
        },
      },
      yAxis: [
        { ...axis, type: "value", name: "running" },
        {
          ...axis,
          type: "value",
          name: "completed",
          splitLine: { show: false },
        },
      ],
      series: [
        {
          name: "running now",
          type: "line",
          step: "end",
          showSymbol: false,
          lineStyle: { color: STATUS_COLORS.RUNNING, width: 2 },
          itemStyle: { color: STATUS_COLORS.RUNNING },
          areaStyle: { color: STATUS_COLORS.RUNNING, opacity: 0.15 },
          data: series.running,
        },
        {
          name: "completed",
          type: "line",
          yAxisIndex: 1,
          showSymbol: false,
          lineStyle: { color: STATUS_COLORS.PASSED, width: 2 },
          itemStyle: { color: STATUS_COLORS.PASSED },
          data: series.completed,
        },
      ],
    };
  }, [tests, startedAt, token.colorBorder, token.colorBorderSecondary]);
  return <EChart option={option} height={340} />;
};
