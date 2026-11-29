import { Empty, Table, Typography } from "antd";
import type { ColumnsType } from "antd/es/table";
import type React from "react";
import { formatCount as fmt } from "@/components/TestInsights/insights";
import { DailySparkline, LabelLink } from "./common";
import type { FlakyTest } from "./queries";
import styles from "./TestHealth.module.css";

const columns: ColumnsType<FlakyTest> = [
  {
    title: "Test",
    dataIndex: "label",
    render: (label: string) => <LabelLink label={label} />,
  },
  {
    title: "Flaky days",
    dataIndex: "flakyDays",
    align: "right",
    width: 110,
    render: fmt,
  },
  {
    title: "Passed on retry",
    dataIndex: "flakyRuns",
    align: "right",
    width: 130,
    render: fmt,
  },
  {
    title: "Failed",
    dataIndex: "failed",
    align: "right",
    width: 90,
    render: fmt,
  },
  {
    title: "Runs",
    dataIndex: "runs",
    align: "right",
    width: 80,
    render: fmt,
  },
  {
    title: "Daily median",
    key: "daily",
    width: 140,
    render: (_, t) => <DailySparkline daily={t.daily} />,
  },
];

interface Props {
  flaky: FlakyTest[];
}

/** Tests that needed a retry to pass, or both passed and failed on a day. */
export const FlakyTests: React.FC<Props> = ({ flaky }) => (
  <>
    <Typography.Text type="secondary" className={styles.note}>
      A flaky day has a run that passed only on retry, or both a passed and a
      failed run.
    </Typography.Text>
    <Table
      size="small"
      rowKey="label"
      columns={columns}
      dataSource={flaky}
      pagination={flaky.length > 20 ? { pageSize: 20 } : false}
      locale={{ emptyText: <Empty description="No flaky tests" /> }}
    />
  </>
);
