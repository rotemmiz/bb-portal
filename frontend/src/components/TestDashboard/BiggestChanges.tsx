import { Link } from "@tanstack/react-router";
import { Segmented, Table, type TableColumnsType, Typography } from "antd";
import type React from "react";
import { useMemo, useState } from "react";
import {
  MIN_ABS_DELTA_MS,
  MIN_BASELINE_RUNS,
  SLOWER_RATIO,
  STATUS_COLORS,
} from "@/components/TestInsights/constants";
import {
  formatCount as fmt,
  formatDelta,
  formatDurationMs,
} from "@/components/TestInsights/insights";
import { TestStatusTag } from "@/components/TestStatusTag";
import { Sparkline } from "./Sparkline";
import {
  type BaselineState,
  BIGGEST_CHANGES_LIMIT,
  biggestChanges,
  type ChangeSegment,
  type ComparedRow,
  type TestSummaryStats,
} from "./summary";
import styles from "./TestDashboard.module.css";

const fasterText = (1 / SLOWER_RATIO).toFixed(2);

const getColumns = (invocationId: string): TableColumnsType<ComparedRow> => [
  {
    key: "label",
    title: "Test target",
    ellipsis: true,
    render: (_, r) => (
      <Link
        to="/bazel-invocations/$invocationID/tests/$testSummaryID"
        params={{
          invocationID: invocationId,
          testSummaryID: r.row.testSummaryID,
        }}
        className={styles.label}
        title={r.row.label}
        // The row click navigates too; let the link handle its own clicks.
        onClick={(e) => e.stopPropagation()}
      >
        {r.row.label}
      </Link>
    ),
  },
  {
    key: "status",
    title: "Status",
    width: 120,
    render: (_, r) =>
      r.row.cached ? "Cached" : <TestStatusTag status={r.row.status} />,
  },
  {
    key: "this",
    title: "This run",
    width: 100,
    render: (_, r) => <b>{formatDurationMs(r.row.durationMs ?? null)}</b>,
  },
  {
    key: "usual",
    title: "Usual",
    width: 100,
    render: (_, r) => formatDurationMs(r.baseline?.medianMs ?? null),
  },
  {
    key: "delta",
    title: "Δ",
    width: 90,
    render: (_, r) => {
      if (r.delta === null) return "—";
      const color =
        r.change === "slower"
          ? STATUS_COLORS.FAILED
          : r.change === "faster"
            ? STATUS_COLORS.PASSED
            : undefined;
      return <b style={{ color }}>{formatDelta(r.delta)}</b>;
    },
  },
  {
    key: "queued",
    title: "Queued",
    width: 90,
    render: (_, r) => (
      <Typography.Text type="secondary">
        {formatDurationMs(r.row.queueMs ?? null)}
      </Typography.Text>
    ),
  },
  {
    key: "spark",
    title: "Last runs → this",
    width: 150,
    render: (_, r) => (
      <Sparkline
        recent={r.baseline?.recent ?? []}
        current={r.row.durationMs ?? null}
      />
    ),
  },
  {
    key: "shards",
    title: "Shards",
    width: 70,
    // Bazel reports 0 shards for an unsharded test.
    render: (_, r) => Math.max(1, r.row.shardCount),
  },
];

interface Props {
  invocationId: string;
  stats: TestSummaryStats;
  baselineState: BaselineState;
  onOpenTest: (testSummaryID: string) => void;
}

export const BiggestChanges: React.FC<Props> = ({
  invocationId,
  stats,
  baselineState,
  onOpenTest,
}) => {
  const [segment, setSegment] = useState<ChangeSegment>("slower");
  const columns = useMemo(() => getColumns(invocationId), [invocationId]);
  const needsBaselines = segment !== "flakyOrFailed";
  const rows = useMemo(
    () => biggestChanges(stats.rows, segment),
    [stats.rows, segment],
  );
  const flakyOrFailed = stats.counts.flaky + stats.counts.failed;
  return (
    <div data-biggest-changes>
      <Segmented<ChangeSegment>
        value={segment}
        onChange={setSegment}
        options={[
          {
            value: "slower",
            label: `Slower than usual (${fmt(stats.slower)})`,
          },
          {
            value: "faster",
            label: `Faster than usual (${fmt(stats.faster)})`,
          },
          {
            value: "flakyOrFailed",
            label: `Flaky / failed (${fmt(flakyOrFailed)})`,
          },
        ]}
        className={styles.segmented}
      />
      <Table<ComparedRow>
        size="small"
        columns={columns}
        dataSource={rows}
        rowKey={(r) => r.row.testSummaryID}
        pagination={false}
        loading={needsBaselines && baselineState === "loading"}
        locale={
          needsBaselines && baselineState === "unavailable"
            ? { emptyText: "Baselines unavailable" }
            : undefined
        }
        scroll={{ x: 900 }}
        rowClassName={styles.clickableRow}
        onRow={(r) => ({ onClick: () => onOpenTest(r.row.testSummaryID) })}
      />
      <Typography.Text type="secondary" className={styles.note}>
        Only tests with at least {MIN_BASELINE_RUNS} earlier uncached runs that
        took more than {SLOWER_RATIO}× (or under {fasterText}×) their usual time
        and differed by more than {MIN_ABS_DELTA_MS / 1000}s are listed, sorted
        by how unusual the run is for that test. Showing the top{" "}
        {BIGGEST_CHANGES_LIMIT}.
      </Typography.Text>
    </div>
  );
};
