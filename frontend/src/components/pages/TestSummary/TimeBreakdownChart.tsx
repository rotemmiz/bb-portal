import { Empty, theme } from "antd";
import type React from "react";
import { useMemo } from "react";
import { EChart, type EChartsOption } from "@/components/charts/EChart";
import {
  formatDurationMs,
  type TimingBreakdown,
} from "@/components/TestInsights/insights";
import { type Attempt, attemptLabel } from "./detail";

const PARTS: { key: keyof TimingBreakdown; color: string }[] = [
  { key: "queue", color: "#8250df" },
  { key: "fetch", color: "#2f6fed" },
  { key: "setup", color: "#0ea5e9" },
  { key: "execution", color: "#e8590c" },
  { key: "processOutputs", color: "#1f9d55" },
  { key: "upload", color: "#14b8a6" },
  { key: "network", color: "#adb5bd" },
];

const BAR_ROW_PX = 36;

interface Props {
  attempts: Attempt[];
  runs: number;
}

/** Bazel's timing breakdown per attempt; attempts without one are omitted. */
export const TimeBreakdownChart: React.FC<Props> = ({ attempts, runs }) => {
  const { token } = theme.useToken();
  const withBreakdown = useMemo(
    () => attempts.filter((a) => a.breakdown !== null),
    [attempts],
  );

  const option = useMemo<EChartsOption>(() => {
    const axis = {
      axisLine: { lineStyle: { color: token.colorBorder } },
      splitLine: { lineStyle: { color: token.colorBorderSecondary } },
    };
    return {
      animation: false,
      grid: { left: 8, right: 16, top: 56, bottom: 28, containLabel: true },
      legend: { top: 0, itemWidth: 12 },
      tooltip: {
        trigger: "axis",
        axisPointer: { type: "shadow" },
        valueFormatter: (v: unknown) => formatDurationMs(Number(v) * 1000),
      },
      yAxis: {
        ...axis,
        type: "category",
        inverse: true,
        data: withBreakdown.map((a) => attemptLabel(a, runs)),
      },
      xAxis: { ...axis, type: "value", name: "s" },
      series: PARTS.map((part) => ({
        name: part.key,
        type: "bar",
        stack: "time",
        barMaxWidth: 22,
        itemStyle: { color: part.color },
        data: withBreakdown.map((a) => (a.breakdown?.[part.key] ?? 0) / 1000),
      })),
    };
  }, [withBreakdown, runs, token.colorBorder, token.colorBorderSecondary]);

  if (withBreakdown.length === 0) {
    return <Empty description="Bazel reported no timing breakdown" />;
  }
  return (
    <EChart
      option={option}
      height={Math.max(220, 90 + withBreakdown.length * BAR_ROW_PX)}
      label="Where the time went"
    />
  );
};
