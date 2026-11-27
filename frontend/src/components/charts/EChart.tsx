import { theme } from "antd";
import {
  BarChart,
  BoxplotChart,
  LineChart,
  ScatterChart,
} from "echarts/charts";
import {
  DataZoomComponent,
  GridComponent,
  LegendComponent,
  MarkLineComponent,
  TooltipComponent,
} from "echarts/components";
import * as echarts from "echarts/core";
import { CanvasRenderer } from "echarts/renderers";
import type React from "react";
import { useEffect, useRef } from "react";

echarts.use([
  LineChart,
  ScatterChart,
  BarChart,
  BoxplotChart,
  GridComponent,
  TooltipComponent,
  DataZoomComponent,
  LegendComponent,
  MarkLineComponent,
  CanvasRenderer,
]);

export type EChartsOption = echarts.EChartsCoreOption;

interface EChartProps {
  option: EChartsOption;
  height: number | string;
  onEvents?: Record<string, (p: unknown) => void>;
  /** Replace the option instead of merging; resets dataZoom. */
  notMerge?: boolean;
  /** Accessible name of the chart. */
  label?: string;
}

export const EChart: React.FC<EChartProps> = ({
  option,
  height,
  onEvents,
  notMerge = false,
  label,
}) => {
  const { token } = theme.useToken();
  const containerRef = useRef<HTMLDivElement>(null);
  const chartRef = useRef<echarts.ECharts | null>(null);
  const eventsRef = useRef(onEvents);
  eventsRef.current = onEvents;
  const eventNames = Object.keys(onEvents ?? {}).join(",");

  useEffect(() => {
    const el = containerRef.current;
    if (!el) return;
    const chart = echarts.init(el);
    chartRef.current = chart;
    const observer = new ResizeObserver(() => chart.resize());
    observer.observe(el);
    return () => {
      observer.disconnect();
      chart.dispose();
      chartRef.current = null;
    };
  }, []);

  useEffect(() => {
    const chart = chartRef.current;
    if (!chart) return;
    const names = eventNames ? eventNames.split(",") : [];
    for (const name of names) {
      chart.on(name, (p: unknown) => eventsRef.current?.[name]?.(p));
    }
    return () => {
      for (const name of names) chart.off(name);
    };
  }, [eventNames]);

  useEffect(() => {
    chartRef.current?.setOption(
      {
        textStyle: { color: token.colorTextSecondary },
        ...(option as object),
      },
      { notMerge, lazyUpdate: true },
    );
  }, [option, notMerge, token.colorTextSecondary]);

  return (
    <div
      ref={containerRef}
      role="img"
      aria-label={label ?? "chart"}
      style={{ width: "100%", height }}
    />
  );
};
