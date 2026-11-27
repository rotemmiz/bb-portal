import { Link } from "@tanstack/react-router";
import { Table, type TableColumnsType, Tag } from "antd";
import type React from "react";
import { useMemo } from "react";
import { STATUS_COLORS } from "@/components/TestInsights/constants";
import {
  classify,
  deltaRatio,
  formatDelta,
  formatDurationMs,
} from "@/components/TestInsights/insights";
import { RunStatus } from "@/components/TestInsights/RunStatus";
import type { HistoryPoint, Usual } from "./detail";
import styles from "./TestSummary.module.css";

const PAGE_SIZE = 20;

const formatWhen = (iso: string) =>
  new Date(iso).toLocaleString(undefined, {
    day: "numeric",
    month: "short",
    hour: "2-digit",
    minute: "2-digit",
  });

interface Props {
  points: HistoryPoint[];
  thisId: string;
  thisStartMs: number;
  usual: Usual | undefined;
  /** Whether this run is still in progress. */
  live: boolean;
}

/** Every run of the test in the window, newest first, this run marked. */
export const RunsTable: React.FC<Props> = ({
  points,
  thisId,
  thisStartMs,
  usual,
  live,
}) => {
  const columns = useMemo<TableColumnsType<HistoryPoint>>(
    () => [
      {
        key: "invocation",
        title: "Invocation",
        render: (_, p) => (
          <>
            <Link
              to="/bazel-invocations/$invocationID/tests/$testSummaryID"
              params={{
                invocationID: p.invocationID,
                testSummaryID: p.testSummaryID,
              }}
              className={styles.mono}
            >
              {p.invocationID.slice(0, 8)}
            </Link>{" "}
            {p.testSummaryID === thisId && <Tag color="blue">this</Tag>}
            {p.testSummaryID !== thisId &&
              new Date(p.startedAt).getTime() > thisStartMs && <Tag>later</Tag>}
          </>
        ),
      },
      {
        key: "when",
        title: "When",
        render: (_, p) => formatWhen(p.startedAt),
      },
      { key: "who", title: "Who", render: (_, p) => p.username ?? "—" },
      {
        key: "result",
        title: "Result",
        // Only this run's completeness is known; an empty status of any
        // other run reads as "no result".
        render: (_, p) => (
          <RunStatus
            status={p.status}
            cached={p.cached}
            inProgress={live && p.testSummaryID === thisId}
          />
        ),
      },
      {
        key: "duration",
        title: "Duration",
        render: (_, p) => <b>{formatDurationMs(p.durationMs ?? null)}</b>,
      },
      {
        key: "delta",
        title: "Δ vs usual",
        render: (_, p) => {
          const duration = p.durationMs ?? null;
          if (p.cached) return "—";
          const change = classify(duration, usual, false);
          if (change === "none") return "—";
          const color =
            change === "slower"
              ? STATUS_COLORS.FAILED
              : change === "faster"
                ? STATUS_COLORS.PASSED
                : undefined;
          return (
            <span style={{ color }}>
              {formatDelta(deltaRatio(duration, usual?.medianMs ?? null))}
            </span>
          );
        },
      },
      {
        key: "shards",
        title: "Shards",
        render: (_, p) => Math.max(1, p.shardCount),
      },
      { key: "attempts", title: "Attempts", render: (_, p) => p.attemptCount },
    ],
    [thisId, thisStartMs, usual, live],
  );

  const thisIndex = points.findIndex((p) => p.testSummaryID === thisId);
  const thisPage = thisIndex < 0 ? 1 : Math.floor(thisIndex / PAGE_SIZE) + 1;

  return (
    <div data-section="runs">
      <Table<HistoryPoint>
        rowKey="testSummaryID"
        columns={columns}
        dataSource={points}
        size="small"
        scroll={{ x: "max-content" }}
        pagination={
          points.length > PAGE_SIZE
            ? {
                pageSize: PAGE_SIZE,
                showSizeChanger: false,
                // Open on the page that holds this run.
                defaultCurrent: thisPage,
              }
            : false
        }
        rowClassName={(p) => (p.testSummaryID === thisId ? styles.thisRow : "")}
      />
    </div>
  );
};
