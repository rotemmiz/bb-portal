import { Empty, Table, Typography } from "antd";
import type { ColumnsType } from "antd/es/table";
import type React from "react";
import {
  formatCount as fmt,
  formatDurationMs,
} from "@/components/TestInsights/insights";
import { DailySparkline, LabelLink } from "./common";
import type { SlowTest } from "./queries";
import styles from "./TestHealth.module.css";

const labelColumn: ColumnsType<SlowTest>[number] = {
  title: "Test",
  dataIndex: "label",
  render: (label: string) => <LabelLink label={label} />,
};

const runsColumn: ColumnsType<SlowTest>[number] = {
  title: "Runs",
  dataIndex: "runs",
  align: "right",
  width: 80,
  render: fmt,
};

const dailyColumn: ColumnsType<SlowTest>[number] = {
  title: "Daily median",
  key: "daily",
  width: 140,
  render: (_, t) => <DailySparkline daily={t.daily} />,
};

const slowestColumns: ColumnsType<SlowTest> = [
  labelColumn,
  {
    title: "Total time",
    dataIndex: "totalMs",
    align: "right",
    width: 120,
    render: formatDurationMs,
  },
  {
    title: "Median",
    dataIndex: "medianMs",
    align: "right",
    width: 100,
    render: (ms?: number | null) => formatDurationMs(ms ?? null),
  },
  runsColumn,
  dailyColumn,
];

const slowedDownColumns: ColumnsType<SlowTest> = [
  labelColumn,
  {
    title: "Earlier median",
    dataIndex: "earlierMedianMs",
    align: "right",
    width: 130,
    render: (ms?: number | null) => formatDurationMs(ms ?? null),
  },
  {
    title: "Last 3 days",
    dataIndex: "recentMedianMs",
    align: "right",
    width: 120,
    render: (ms?: number | null) => formatDurationMs(ms ?? null),
  },
  {
    title: "Change",
    key: "change",
    align: "right",
    width: 100,
    render: (_, t) =>
      t.earlierMedianMs && t.recentMedianMs
        ? `${(t.recentMedianMs / t.earlierMedianMs).toFixed(1)}×`
        : "—",
  },
  runsColumn,
  dailyColumn,
];

interface Props {
  slowest: SlowTest[];
  slowedDown: SlowTest[];
}

/** Tests by total test time, and tests that became slower and stayed so. */
export const SlowTests: React.FC<Props> = ({ slowest, slowedDown }) => (
  <>
    <Typography.Title level={5}>Most test time</Typography.Title>
    <Typography.Text type="secondary" className={styles.note}>
      Typical duration × uncached runs over the window: where test time goes.
      Medians are approximate.
    </Typography.Text>
    <Table
      size="small"
      rowKey="label"
      columns={slowestColumns}
      dataSource={slowest}
      pagination={slowest.length > 20 ? { pageSize: 20 } : false}
      locale={{ emptyText: <Empty description="No uncached test runs" /> }}
    />
    <Typography.Title level={5} style={{ marginTop: 24 }}>
      Slowed down
    </Typography.Title>
    <Typography.Text type="secondary" className={styles.note}>
      The median over the last 3 days is at least 1.5× and more than 5 s above
      the median of the earlier days, with at least 5 runs on each side.
    </Typography.Text>
    <Table
      size="small"
      rowKey="label"
      columns={slowedDownColumns}
      dataSource={slowedDown}
      pagination={slowedDown.length > 20 ? { pageSize: 20 } : false}
      locale={{ emptyText: <Empty description="No test slowed down" /> }}
    />
  </>
);
