import { Link } from "@tanstack/react-router";
import { Table, Tag, Typography } from "antd";
import type { ColumnsType } from "antd/es/table";
import type React from "react";
import { useMemo } from "react";
import { EChart } from "@/components/charts/EChart";
import { formatCount as fmt } from "@/components/TestInsights/insights";
import type { TestRun } from "./queries";
import {
  attemptsSummary,
  countRuns,
  dailyRatesOption,
  GROUPS,
  groupOf,
  MARK_SYMBOLS,
  type RunDay,
  runMark,
  runText,
} from "./runOutcomes";
import { OUTCOME_NAMES } from "./runsChart";
import styles from "./TestHealth.module.css";

const dayLabel = (day: number) =>
  new Date(day).toLocaleDateString("en-US", {
    weekday: "short",
    month: "short",
    day: "numeric",
    timeZone: "UTC",
  });

function Legend() {
  return (
    <div className={styles.runLegend}>
      {GROUPS.map((g) => (
        <span key={g.key}>
          <span className={styles.runSquare} style={{ background: g.color }} />{" "}
          {g.name}
        </span>
      ))}
      <span>
        {MARK_SYMBOLS.crash} crash · {MARK_SYMBOLS.timeout} timeout
      </span>
    </div>
  );
}

function dayTotals(runs: TestRun[]): string {
  const c = countRuns(runs);
  const parts = [`${fmt(c.total)} runs`];
  if (c.flaky) parts.push(`${fmt(c.flaky)} flaky`);
  if (c.failed) parts.push(`${fmt(c.failed)} failed`);
  if (c.crashes) parts.push(`${fmt(c.crashes)} with a crash`);
  if (c.timeouts) parts.push(`${fmt(c.timeouts)} with a timeout`);
  if (c.notRun) parts.push(`${fmt(c.notRun)} did not run`);
  return parts.join(" · ");
}

/** Option 1: one square per run, one row per day, newest day first. */
export const RunStrip: React.FC<{ days: RunDay[] }> = ({ days }) => (
  <div>
    <Legend />
    <div className={styles.runStrip}>
      {days.map((d) => (
        <div key={d.day} className={styles.runRow}>
          <span className={styles.runDay}>{dayLabel(d.day)}</span>
          <div className={styles.runSquares}>
            {d.runs.length === 0 ? (
              <Typography.Text type="secondary">No runs</Typography.Text>
            ) : (
              d.runs.map((r) => {
                const mark = runMark(r);
                return (
                  <Link
                    key={`${r.invocationId}-${r.startedAt}`}
                    to="/bazel-invocations/$invocationID"
                    params={{ invocationID: r.invocationId }}
                    className={styles.runSquare}
                    style={{ background: groupOf(r).color }}
                    title={`${runText(r)}\nClick to open the build`}
                    aria-label={OUTCOME_NAMES[r.outcome]}
                  >
                    {mark && MARK_SYMBOLS[mark]}
                  </Link>
                );
              })
            )}
          </div>
          {d.runs.length > 0 && (
            <Typography.Text type="secondary" className={styles.runTotals}>
              {dayTotals(d.runs)}
            </Typography.Text>
          )}
        </div>
      ))}
    </div>
  </div>
);

/** Option 2: the daily share of flaky, failed and crashed runs. */
export const DailyRates: React.FC<{ days: RunDay[] }> = ({ days }) => {
  const option = useMemo(() => dailyRatesOption(days), [days]);
  return <EChart option={option} height={260} label="Daily rates" />;
};

const problemColumns: ColumnsType<TestRun> = [
  {
    title: "Started (UTC)",
    key: "started",
    width: 150,
    render: (_, r) =>
      new Date(r.startedAt).toISOString().slice(0, 16).replace("T", " "),
  },
  {
    title: "Outcome",
    key: "outcome",
    width: 220,
    render: (_, r) => {
      const mark = runMark(r);
      return (
        <Tag color={groupOf(r).color}>
          {mark && `${MARK_SYMBOLS[mark]} `}
          {OUTCOME_NAMES[r.outcome]}
        </Tag>
      );
    },
  },
  {
    title: "Attempts",
    key: "attempts",
    render: (_, r) => attemptsSummary(r),
  },
  {
    title: "Build",
    key: "build",
    width: 90,
    render: (_, r) => (
      <Link
        to="/bazel-invocations/$invocationID"
        params={{ invocationID: r.invocationId }}
      >
        Open
      </Link>
    ),
  },
];

/**
 * Option 3: one bar with the share of each outcome over the window, and a
 * list of the runs that did not pass cleanly.
 */
export const RunSummary: React.FC<{ runs: TestRun[] }> = ({ runs }) => {
  const c = countRuns(runs);
  const problems = runs.filter(
    (r) => groupOf(r).key !== "passed" || runMark(r) !== undefined,
  );
  return (
    <div>
      <div className={styles.shareBar}>
        {GROUPS.filter((g) => c[g.key] > 0).map((g) => (
          <div
            key={g.key}
            style={{ flexGrow: c[g.key], background: g.color }}
            title={`${g.name}: ${fmt(c[g.key])}`}
          />
        ))}
      </div>
      <div className={styles.runLegend}>
        <span>{fmt(c.total)} runs:</span>
        {GROUPS.filter((g) => c[g.key] > 0).map((g) => (
          <span key={g.key}>
            <span
              className={styles.runSquare}
              style={{ background: g.color }}
            />{" "}
            {g.name} {fmt(c[g.key])} ({((100 * c[g.key]) / c.total).toFixed(1)}
            %)
          </span>
        ))}
        {(c.crashes > 0 || c.timeouts > 0) && (
          <span>
            {fmt(c.crashes)} with a crash · {fmt(c.timeouts)} with a timeout
          </span>
        )}
      </div>
      <Table
        size="small"
        rowKey={(r) => `${r.invocationId}-${r.startedAt}`}
        columns={problemColumns}
        dataSource={problems}
        pagination={problems.length > 20 ? { pageSize: 20 } : false}
        locale={{ emptyText: "Every run passed on its first attempt" }}
      />
    </div>
  );
};
