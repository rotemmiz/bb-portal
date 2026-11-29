import { Empty, Table, Typography } from "antd";
import type { ColumnsType } from "antd/es/table";
import type React from "react";
import { formatCount as fmt } from "@/components/TestInsights/insights";
import { DailySparkline, LabelLink } from "./common";
import type { CrashingTest } from "./queries";
import styles from "./TestHealth.module.css";

const columns: ColumnsType<CrashingTest> = [
  {
    title: "Test",
    dataIndex: "label",
    render: (label: string) => <LabelLink label={label} />,
  },
  {
    title: "Crashes",
    dataIndex: "crashes",
    align: "right",
    width: 100,
    render: fmt,
  },
  {
    title: "Timeouts",
    dataIndex: "timeouts",
    align: "right",
    width: 100,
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
  crashing: CrashingTest[];
}

/** Tests whose process died instead of failing an assertion. */
export const CrashingTests: React.FC<Props> = ({ crashing }) => (
  <>
    <Typography.Text type="secondary" className={styles.note}>
      The test process died: a timeout, an exit code other than 0 or 1, or a
      crash marker in the log.
    </Typography.Text>
    <Table
      size="small"
      rowKey="label"
      columns={columns}
      dataSource={crashing}
      pagination={crashing.length > 20 ? { pageSize: 20 } : false}
      locale={{ emptyText: <Empty description="No crashing tests" /> }}
    />
  </>
);
