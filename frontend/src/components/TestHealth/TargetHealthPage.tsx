import { useQuery } from "@apollo/client/react";
import { Link } from "@tanstack/react-router";
import { Alert, Card, Empty, Skeleton, Space, Table, Typography } from "antd";
import type { ColumnsType } from "antd/es/table";
import type React from "react";
import { useMemo } from "react";
import dashboardStyles from "@/components/TestDashboard/TestDashboard.module.css";
import { KpiTile } from "@/components/TestDashboard/TestKpis";
import { STATUS_COLORS } from "@/components/TestInsights/constants";
import {
  formatCount as fmt,
  formatDurationMs,
} from "@/components/TestInsights/insights";
import {
  DEFAULT_WINDOW_DAYS,
  ExpandIcon,
  formatDay,
  HealthScopeContext,
  LogScanningNotConfigured,
  ProblemCell,
} from "./common";
import { FingerprintDetail } from "./FingerprintDetail";
import {
  TARGET_HEALTH,
  type TargetFingerprint,
  unmaskTargetHealth,
} from "./queries";
import { DailyRates, RunStrip, RunSummary } from "./RunViews";
import { runDays } from "./runOutcomes";
import styles from "./TestHealth.module.css";

const columns: ColumnsType<TargetFingerprint> = [
  {
    title: "Problem",
    key: "problem",
    render: (_, t) => (
      <ProblemCell fingerprint={t.fingerprint} shared={t.shared} />
    ),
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
  label: string;
  source?: string;
  windowDays?: number;
}

/**
 * The health of one test over the window: its daily trend and the errors in
 * its logs, with links to its runs.
 */
export const TargetHealthPage: React.FC<Props> = ({
  label,
  source,
  windowDays = DEFAULT_WINDOW_DAYS,
}) => {
  const { data, loading, error } = useQuery(TARGET_HEALTH, {
    variables: { label, source, windowDays },
    fetchPolicy: "cache-and-network",
  });
  const raw = data?.targetHealth;
  const health = useMemo(() => raw && unmaskTargetHealth(raw), [raw]);
  const latest = data?.findTestSummaries.edges?.[0]?.node;
  const days = useMemo(
    () => (health ? runDays(health.runs, windowDays, new Date()) : []),
    [health, windowDays],
  );
  const scope = useMemo(
    () => ({ source: health?.source ?? source ?? "", windowDays }),
    [health?.source, source, windowDays],
  );

  const header = (
    <Space orientation="vertical" size={4}>
      <Typography.Title
        level={4}
        className={styles.label}
        style={{ margin: 0 }}
      >
        {label}
      </Typography.Title>
      <div className={styles.links}>
        <Link to="/tests/health" search={{ source, windowDays }}>
          All test health
        </Link>
        {latest && (
          <Link
            to="/bazel-invocations/$invocationID/tests/$testSummaryID"
            params={{
              invocationID:
                latest.invocationTarget.bazelInvocation.invocationID,
              testSummaryID: latest.id,
            }}
          >
            Latest run
          </Link>
        )}
        {latest && (
          <Link
            to="/targets/$targetID/tests"
            params={{ targetID: latest.invocationTarget.target.id }}
          >
            Test history
          </Link>
        )}
      </div>
    </Space>
  );

  if (!data) {
    return (
      <Space orientation="vertical" size="middle" className={styles.page}>
        {header}
        {loading ? (
          <Skeleton active paragraph={{ rows: 8 }} />
        ) : (
          error && (
            <Alert
              type="warning"
              showIcon
              title="Could not load the health of this test"
              description={error.message}
            />
          )
        )}
      </Space>
    );
  }

  if (!health) {
    return (
      <Space orientation="vertical" size="middle" className={styles.page}>
        {header}
        <Empty
          description={`No test health data for this test in the last ${windowDays} days${source ? ` of the ${source} build source` : ""}.`}
        />
      </Space>
    );
  }

  const runs = health.daily.reduce(
    (n, d) => n + d.passed + d.failed + d.flaky,
    0,
  );
  const attempts = health.daily.reduce((n, d) => n + d.runs, 0);
  const slow = health.slow;
  return (
    <HealthScopeContext.Provider value={scope}>
      <Space orientation="vertical" size="middle" className={styles.page}>
        {header}
        {error && (
          <Alert
            type="warning"
            showIcon
            title="Could not refresh the health of this test"
            description={error.message}
          />
        )}
        <Typography.Text type="secondary">
          Last {windowDays} days
          {health.source ? ` of the ${health.source} build source` : ""}
        </Typography.Text>
        <div className={dashboardStyles.kpis}>
          <KpiTile
            title="Runs"
            value={fmt(runs)}
            subtitle={`${fmt(attempts)} attempts`}
          />
          <KpiTile
            title="Median"
            value={formatDurationMs(slow?.medianMs ?? null)}
            subtitle={
              slow?.recentMedianMs != null
                ? `${formatDurationMs(slow.recentMedianMs)} over the last 3 days`
                : "approximate"
            }
          />
          <KpiTile
            title="Test time"
            value={formatDurationMs(slow?.totalMs ?? 0)}
            subtitle="sum of all runs"
          />
          <KpiTile
            title="Flaky days"
            value={fmt(health.flaky?.flakyDays ?? 0)}
            subtitle={`${fmt(health.flaky?.flakyRuns ?? 0)} passed on retry`}
            color={health.flaky ? STATUS_COLORS.FLAKY : undefined}
          />
          <KpiTile
            title="Crashes"
            value={fmt(health.crashing?.crashes ?? 0)}
            subtitle={`${fmt(health.crashing?.timeouts ?? 0)} timeouts`}
            color={health.crashing ? STATUS_COLORS.FAILED : undefined}
          />
        </div>
        <Typography.Text type="secondary">
          A run is the test in one build, with its retries.
          {health.runsTruncated &&
            ` Only the most recent ${fmt(health.runs.length)} runs are shown.`}
          {health.cachedRuns > 0 &&
            ` ${fmt(health.cachedRuns)} cached ${health.cachedRuns === 1 ? "run is" : "runs are"} not shown.`}
        </Typography.Text>
        <Card title="Option 1: every run, by day">
          <RunStrip days={days} />
        </Card>
        <Card title="Option 2: daily rates">
          <DailyRates days={days} />
        </Card>
        <Card title="Option 3: summary and problem runs">
          <RunSummary runs={health.runs} />
        </Card>
        <Card title="Errors in the logs">
          <Typography.Text type="secondary" className={styles.note}>
            Shared problems are seen in many tests and are best fixed once in
            the shared test setup.
          </Typography.Text>
          <Table
            size="small"
            rowKey={(t) => t.fingerprint.id}
            columns={columns}
            dataSource={health.fingerprints}
            pagination={
              health.fingerprints.length > 20 ? { pageSize: 20 } : false
            }
            locale={{
              emptyText: health.logScanning ? (
                <Empty description="No errors found in the logs" />
              ) : (
                <LogScanningNotConfigured />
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
        </Card>
      </Space>
    </HealthScopeContext.Provider>
  );
};
