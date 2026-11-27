import { theme } from "antd";
import type React from "react";
import { useMemo } from "react";
import { EChart, type EChartsOption } from "@/components/charts/EChart";
import { STATUS_COLORS } from "@/components/TestInsights/constants";
import { formatDurationMs } from "@/components/TestInsights/insights";
import {
  type Attempt,
  passedByShard,
  quartiles,
  type ShardPoint,
} from "./detail";

interface Props {
  history: ShardPoint[];
  attempts: Attempt[];
}

/**
 * Box plot of the PASSED attempt durations of each shard over the history
 * window, with this run's attempts as dots.
 */
export const ShardSpreadChart: React.FC<Props> = ({ history, attempts }) => {
  const { token } = theme.useToken();
  const { shards, boxes, counts } = useMemo(() => {
    const byShard = passedByShard(history);
    const shards = [
      ...new Set([...attempts.map((a) => a.shard), ...byShard.keys()]),
    ].sort((a, b) => a - b);
    return {
      shards,
      // Quartiles in seconds; an empty item leaves the shard without a box.
      boxes: shards.map((s) => {
        const q = quartiles(byShard.get(s) ?? []);
        return q ? q.map((ms) => ms / 1000) : [];
      }),
      counts: shards.map((s) => byShard.get(s)?.length ?? 0),
    };
  }, [history, attempts]);

  const option = useMemo<EChartsOption>(() => {
    const axis = {
      axisLine: { lineStyle: { color: token.colorBorder } },
      splitLine: { lineStyle: { color: token.colorBorderSecondary } },
    };
    const index = new Map(shards.map((s, i) => [s, i]));
    const dots = attempts.filter((a) => a.durationMs !== null);
    return {
      animation: false,
      grid: { left: 56, right: 20, top: 24, bottom: 36 },
      tooltip: { trigger: "item" },
      xAxis: {
        ...axis,
        type: "category",
        data: shards.map((s) => `shard ${s}`),
      },
      yAxis: { ...axis, type: "value", name: "s" },
      series: [
        {
          name: "passed runs",
          type: "boxplot",
          data: boxes,
          itemStyle: {
            color: `${token.colorPrimary}1a`,
            borderColor: token.colorPrimary,
          },
          tooltip: {
            formatter: (p: unknown) => {
              const { dataIndex, value } = p as {
                dataIndex: number;
                value: number[];
              };
              // ECharts prefixes the category index to the box values.
              const [min, q1, med, q3, max] = value.slice(-5);
              const f = (s: number) => formatDurationMs(s * 1000);
              return `shard ${shards[dataIndex]} · ${counts[dataIndex]} passed attempts<br>median <b>${f(med)}</b> · Q1 ${f(q1)} · Q3 ${f(q3)}<br>min ${f(min)} · max ${f(max)}`;
            },
          },
        },
        {
          name: "this run",
          type: "scatter",
          symbolSize: 14,
          z: 10,
          data: dots.map((a) => ({
            value: [index.get(a.shard) ?? 0, (a.durationMs ?? 0) / 1000],
            itemStyle: {
              color:
                a.status === "PASSED"
                  ? STATUS_COLORS.PASSED
                  : STATUS_COLORS.FAILED,
              borderColor: "#fff",
              borderWidth: 2,
            },
          })),
          tooltip: {
            formatter: (p: unknown) => {
              const { dataIndex } = p as { dataIndex: number };
              const a = dots[dataIndex];
              return a
                ? `this run · shard ${a.shard} attempt ${a.attempt}<br>${a.status} · <b>${formatDurationMs(a.durationMs)}</b>`
                : "";
            },
          },
        },
      ],
    };
  }, [
    shards,
    boxes,
    counts,
    attempts,
    token.colorBorder,
    token.colorBorderSecondary,
    token.colorPrimary,
  ]);

  return <EChart option={option} height={340} label="Shard spread" />;
};
