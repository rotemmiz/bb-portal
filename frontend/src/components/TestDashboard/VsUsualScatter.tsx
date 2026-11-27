import { theme } from "antd";
import type React from "react";
import { useMemo } from "react";
import { EChart, type EChartsOption } from "@/components/charts/EChart";
import { STATUS_COLORS } from "@/components/TestInsights/constants";
import {
  escapeHtml,
  formatDurationMs,
} from "@/components/TestInsights/insights";
import type { ComparedRow } from "./summary";

/** [usual s, this run s, label, testSummaryID] */
type Point = [number, number, string, string];

const MIN_SECONDS = 0.1;

type Groups = Record<"same" | "slower" | "faster", Point[]>;

/**
 * The point behind a tooltip or click event. Large-mode series report indices
 * rather than the data item, so look it up by series and index.
 */
function pointAt(groups: Groups, event: unknown): Point | undefined {
  const { seriesIndex, dataIndex } = event as {
    seriesIndex?: number;
    dataIndex?: number;
  };
  if (seriesIndex === undefined || dataIndex === undefined) return undefined;
  const series = [undefined, groups.same, groups.faster, groups.slower];
  return series[seriesIndex]?.[dataIndex];
}

interface Props {
  rows: ComparedRow[];
  onOpenTest: (testSummaryID: string) => void;
}

export const VsUsualScatter: React.FC<Props> = ({ rows, onOpenTest }) => {
  const { token } = theme.useToken();
  const { groups, max } = useMemo(() => {
    const groups: Groups = {
      same: [],
      slower: [],
      faster: [],
    };
    let hi = 1;
    for (const r of rows) {
      if (r.change === "none" || r.baseline?.medianMs == null) continue;
      const usual = Math.max(r.baseline.medianMs / 1000, MIN_SECONDS);
      const current = Math.max((r.row.durationMs ?? 0) / 1000, MIN_SECONDS);
      hi = Math.max(hi, usual, current);
      groups[r.change].push([usual, current, r.row.label, r.row.testSummaryID]);
    }
    return { groups, max: 10 ** Math.ceil(Math.log10(hi)) };
  }, [rows]);

  const option = useMemo<EChartsOption>(() => {
    const axis = {
      type: "log",
      min: MIN_SECONDS,
      max,
      axisLine: { lineStyle: { color: token.colorBorder } },
      splitLine: { lineStyle: { color: token.colorBorderSecondary } },
    };
    return {
      animation: false,
      grid: { left: 60, right: 20, top: 30, bottom: 46 },
      tooltip: {
        trigger: "item",
        formatter: (p: unknown) => {
          const d = pointAt(groups, p);
          if (!d) return "";
          return `<div style="max-width:420px;white-space:normal;font-family:monospace">${escapeHtml(d[2])}</div>usual <b>${formatDurationMs(d[0] * 1000)}</b> → this run <b>${formatDurationMs(d[1] * 1000)}</b>`;
        },
      },
      xAxis: {
        ...axis,
        name: "usual (s)",
        nameLocation: "middle",
        nameGap: 28,
      },
      yAxis: { ...axis, name: "this run (s)" },
      series: [
        {
          type: "line",
          data: [
            [MIN_SECONDS, MIN_SECONDS],
            [max, max],
          ],
          showSymbol: false,
          silent: true,
          lineStyle: { color: token.colorTextQuaternary, type: "dashed" },
          z: 1,
        },
        {
          name: "about the same",
          type: "scatter",
          large: true,
          largeThreshold: 2000,
          symbolSize: 4,
          itemStyle: { color: "rgba(140,149,159,.45)" },
          data: groups.same,
        },
        {
          name: "unusually fast",
          type: "scatter",
          symbolSize: 6,
          itemStyle: { color: STATUS_COLORS.PASSED },
          data: groups.faster,
        },
        {
          name: "unusually slow",
          type: "scatter",
          symbolSize: 6,
          itemStyle: { color: STATUS_COLORS.FAILED },
          data: groups.slower,
        },
      ],
    };
  }, [
    groups,
    max,
    token.colorBorder,
    token.colorBorderSecondary,
    token.colorTextQuaternary,
  ]);

  const onEvents = useMemo(
    () => ({
      click: (p: unknown) => {
        const point = pointAt(groups, p);
        if (point) onOpenTest(point[3]);
      },
    }),
    [groups, onOpenTest],
  );

  return <EChart option={option} height={340} onEvents={onEvents} />;
};
