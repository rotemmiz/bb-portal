import { theme } from "antd";
import type React from "react";
import { useMemo } from "react";
import { EChart, type EChartsOption } from "@/components/charts/EChart";
import { STATUS_COLORS } from "@/components/TestInsights/constants";
import {
  escapeHtml,
  formatDurationMs,
} from "@/components/TestInsights/insights";
import { FAILING_STATUSES, type HistoryPoint } from "./detail";

interface Datum {
  value: [number, number];
  id: string;
  point: HistoryPoint;
  itemStyle?: { opacity: number };
}

type Group = "passed" | "flaky" | "failed" | "other" | "cached";

const groupOf = (p: HistoryPoint): Group => {
  if (p.cached) return "cached";
  if (p.status === "PASSED") return "passed";
  if (p.status === "FLAKY") return "flaky";
  if (FAILING_STATUSES.has(p.status)) return "failed";
  return "other";
};

interface Props {
  points: HistoryPoint[];
  thisId: string;
  thisStartMs: number;
  usualMs: number | null;
  /** Whether this run is still in progress. */
  live: boolean;
  onOpen: (point: HistoryPoint) => void;
}

export const HistoryChart: React.FC<Props> = ({
  points,
  thisId,
  thisStartMs,
  usualMs,
  live,
  onOpen,
}) => {
  const { token } = theme.useToken();
  const groups = useMemo(() => {
    const out: Record<Group | "this", Datum[]> = {
      passed: [],
      flaky: [],
      failed: [],
      other: [],
      cached: [],
      this: [],
    };
    for (const p of points) {
      if (p.durationMs == null) continue;
      const t = new Date(p.startedAt).getTime();
      const datum: Datum = {
        value: [t, p.durationMs / 1000],
        id: p.testSummaryID,
        point: p,
      };
      if (p.testSummaryID === thisId) {
        out.this.push(datum);
        continue;
      }
      if (t > thisStartMs) datum.itemStyle = { opacity: 0.5 };
      out[groupOf(p)].push(datum);
    }
    return out;
  }, [points, thisId, thisStartMs]);

  const option = useMemo<EChartsOption>(() => {
    const axis = {
      axisLine: { lineStyle: { color: token.colorBorder } },
      splitLine: { lineStyle: { color: token.colorBorderSecondary } },
    };
    const scatter = (name: string, data: Datum[], color: string, size = 9) => ({
      name,
      type: "scatter",
      symbolSize: size,
      itemStyle: { color },
      data,
    });
    return {
      animation: false,
      grid: { left: 64, right: 72, top: 40, bottom: 64 },
      legend: { top: 0 },
      tooltip: {
        trigger: "item",
        formatter: (p: unknown) => {
          const d = (p as { data?: Datum }).data;
          if (!d?.point) return "";
          const r = d.point;
          const when = new Date(r.startedAt).toLocaleString();
          const isThis = r.testSummaryID === thisId;
          const empty = isThis && live ? "running" : "no result";
          const status = r.cached ? "CACHED" : r.status || empty;
          const later = !isThis && d.value[0] > thisStartMs;
          return `<b style="font-family:monospace">${r.invocationID.slice(0, 8)}</b>${r.username ? ` · ${escapeHtml(r.username)}` : ""}<br>${escapeHtml(status)} · <b>${formatDurationMs(r.durationMs ?? null)}</b>${later ? " · later" : ""}<br><span style="opacity:.7">${when}</span>`;
        },
      },
      xAxis: { ...axis, type: "time" },
      yAxis: {
        ...axis,
        type: "value",
        name: "execution time (s)",
        nameTextStyle: { align: "left" },
      },
      dataZoom: [{ type: "inside" }, { type: "slider", height: 18, bottom: 8 }],
      series: [
        {
          ...scatter("passed", groups.passed, STATUS_COLORS.PASSED),
          markLine:
            usualMs === null
              ? { data: [] }
              : {
                  silent: true,
                  symbol: "none",
                  lineStyle: {
                    color: token.colorPrimary,
                    type: "dashed",
                    width: 2,
                  },
                  label: {
                    color: token.colorPrimary,
                    fontWeight: 600,
                    position: "insideEndTop",
                    formatter: `usual ${formatDurationMs(usualMs)}`,
                  },
                  data: [{ yAxis: usualMs / 1000 }],
                },
        },
        scatter("flaky", groups.flaky, STATUS_COLORS.FLAKY, 13),
        scatter("failed", groups.failed, STATUS_COLORS.FAILED, 13),
        scatter("no result", groups.other, STATUS_COLORS.NO_RESULT),
        {
          name: "cached",
          type: "scatter",
          symbol: "diamond",
          symbolSize: 9,
          itemStyle: {
            color: "transparent",
            borderColor: STATUS_COLORS.CACHED,
            borderWidth: 1.5,
          },
          data: groups.cached,
        },
        {
          name: "this run",
          type: "scatter",
          symbol: "pin",
          symbolSize: 40,
          itemStyle: { color: token.colorPrimary },
          z: 10,
          data: groups.this,
        },
      ],
    };
  }, [
    groups,
    usualMs,
    live,
    thisId,
    thisStartMs,
    token.colorBorder,
    token.colorBorderSecondary,
    token.colorPrimary,
  ]);

  const onEvents = useMemo(
    () => ({
      click: (p: unknown) => {
        const d = (p as { data?: Datum }).data;
        if (d?.point) onOpen(d.point);
      },
    }),
    [onOpen],
  );

  return (
    <EChart
      option={option}
      height={380}
      onEvents={onEvents}
      label="Run history"
    />
  );
};
