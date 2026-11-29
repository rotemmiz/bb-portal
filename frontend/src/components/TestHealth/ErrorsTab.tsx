import { Empty, Table, Typography } from "antd";
import type { ColumnsType } from "antd/es/table";
import type React from "react";
import { formatCount as fmt } from "@/components/TestInsights/insights";
import { ExpandIcon, formatDay, LabelLink, ProblemCell } from "./common";
import { FingerprintDetail } from "./FingerprintDetail";
import type { TargetFingerprint } from "./queries";
import styles from "./TestHealth.module.css";

const columns: ColumnsType<TargetFingerprint> = [
  {
    title: "Test",
    dataIndex: "label",
    render: (label: string) => <LabelLink label={label} />,
  },
  {
    title: "Problem",
    key: "problem",
    render: (_, t) => <ProblemCell fingerprint={t.fingerprint} />,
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
    key: "lastSeen",
    width: 120,
    render: (_, t) => formatDay(t.fingerprint.lastSeen),
  },
];

interface Props {
  errors: TargetFingerprint[];
}

/** Errors and exceptions of single tests, bad exceptions first. */
export const ErrorsTab: React.FC<Props> = ({ errors }) => (
  <>
    <Typography.Text type="secondary" className={styles.note}>
      Errors and exceptions in the logs of single tests, also of tests that
      pass. Exceptions that almost always mean a programming bug are tagged and
      listed first.
    </Typography.Text>
    <Table
      size="small"
      rowKey={(t) => `${t.label} ${t.fingerprint.id}`}
      columns={columns}
      dataSource={errors}
      pagination={errors.length > 20 ? { pageSize: 20 } : false}
      locale={{
        emptyText: (
          <Empty description="No test-specific errors in this window" />
        ),
      }}
      expandable={{
        expandIcon: ExpandIcon,
        expandedRowRender: (t) => (
          <FingerprintDetail
            fingerprint={t.fingerprint}
            label={t.label}
            runsWith={t.runsWith}
            occurrences={t.occurrences}
          />
        ),
      }}
    />
  </>
);
