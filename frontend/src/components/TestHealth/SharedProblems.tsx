import { Empty, Table, Typography } from "antd";
import type { ColumnsType } from "antd/es/table";
import type React from "react";
import { formatCount as fmt } from "@/components/TestInsights/insights";
import { ExpandIcon, formatDay, ProblemCell } from "./common";
import { FingerprintDetail } from "./FingerprintDetail";
import type { HealthFingerprint } from "./queries";
import styles from "./TestHealth.module.css";

const columns: ColumnsType<HealthFingerprint> = [
  {
    title: "Problem",
    key: "problem",
    render: (_, f) => <ProblemCell fingerprint={f} />,
  },
  {
    title: "Tests",
    dataIndex: "targets",
    align: "right",
    width: 90,
    render: fmt,
  },
  {
    title: "Runs with it",
    dataIndex: "runsWith",
    align: "right",
    width: 120,
    render: fmt,
  },
  {
    title: "Occurrences",
    dataIndex: "occurrences",
    align: "right",
    width: 120,
    render: fmt,
  },
  {
    title: "Last seen",
    dataIndex: "lastSeen",
    width: 120,
    render: formatDay,
  },
];

interface Props {
  problems: HealthFingerprint[];
}

/**
 * Fingerprints seen in many tests: one row per problem of the shared test
 * setup, never one per affected test.
 */
export const SharedProblems: React.FC<Props> = ({ problems }) => (
  <>
    <Typography.Text type="secondary" className={styles.note}>
      Errors seen in many tests point at the shared test setup rather than at
      one test. Each is listed once, with the number of tests it was seen in.
    </Typography.Text>
    <Table
      size="small"
      rowKey="id"
      columns={columns}
      dataSource={problems}
      pagination={problems.length > 20 ? { pageSize: 20 } : false}
      locale={{
        emptyText: <Empty description="No shared problems in this window" />,
      }}
      expandable={{
        expandIcon: ExpandIcon,
        expandedRowRender: (f) => (
          <FingerprintDetail
            fingerprint={f}
            runsWith={f.runsWith}
            occurrences={f.occurrences}
          />
        ),
      }}
    />
  </>
);
