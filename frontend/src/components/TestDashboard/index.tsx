import { useQuery } from "@apollo/client/react";
import { useNavigate } from "@tanstack/react-router";
import { Alert, Badge, Card, Empty, Skeleton, Space, Typography } from "antd";
import type React from "react";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { TABLE_REFRESH_MS } from "@/components/TestInsights/constants";
import { isInvocationLive } from "@/components/TestInsights/liveness";
import { useLiveQuery } from "@/components/TestInsights/useLiveQuery";
import { useLiveRefresh } from "@/components/TestInsights/useLiveRefresh";
import { gql } from "@/graphql/__generated__";
import type { InvocationTestOverviewQuery } from "@/graphql/__generated__/graphql";
import { BiggestChanges } from "./BiggestChanges";
import { ConcurrencyChart } from "./ConcurrencyChart";
import { type Baseline, type BaselineState, summarizeTests } from "./summary";
import styles from "./TestDashboard.module.css";
import { TestKpis } from "./TestKpis";
import { TestProgress } from "./TestProgress";
import { VsUsualScatter } from "./VsUsualScatter";

export const INVOCATION_TEST_OVERVIEW = gql(/* GraphQL */ `
  query InvocationTestOverview($invocationID: UUID!) {
    invocationTestOverview(invocationID: $invocationID) {
      invocationID
      startedAt
      endedAt
      complete
      tests {
        testSummaryID
        targetID
        label
        status
        durationMs
        cached
        shardCount
        attemptCount
        firstStartTime
        lastStopTime
        queueMs
      }
    }
    getBazelInvocation(invocationID: $invocationID) {
      id
      bepCompleted
      exitCodeName
      connectionMetadata {
        id
        timeSinceLastConnectionMillis
      }
    }
  }
`);

export const INVOCATION_TEST_BASELINES = gql(/* GraphQL */ `
  query InvocationTestBaselines($invocationID: UUID!) {
    invocationTestBaselines(invocationID: $invocationID) {
      testSummaryID
      medianMs
      runCount
      recent {
        durationMs
        status
      }
    }
  }
`);

/** Minimum time between baseline refetches while new tests keep appearing. */
export const BASELINE_REFETCH_MS = 30_000;

// An invocation is live until it completes, unless its build tool went away
// without completing it: the same rule as the test detail page and the
// invocation pages. (An unknown invocation never gets here: the document also
// selects getBazelInvocation, which errors with not found, and the parent
// route shows not found first.) Without an overview yet, it is not live.
export const isOverviewLive = (d: InvocationTestOverviewQuery | undefined) =>
  d?.invocationTestOverview != null &&
  !d.invocationTestOverview.complete &&
  isInvocationLive(d.getBazelInvocation);

/**
 * Baselines load in parallel with the overview and never block it. While the
 * invocation is live they are refetched when new tests appeared since the last
 * fetch, or retried after a failure, at most every BASELINE_REFETCH_MS.
 */
function useBaselines(invocationId: string, live: boolean, testCount: number) {
  const { data, error, refetch } = useQuery(INVOCATION_TEST_BASELINES, {
    variables: { invocationID: invocationId },
    // Tens of thousands of rows: keep them out of the normalised cache.
    fetchPolicy: "no-cache",
    notifyOnNetworkStatusChange: false,
  });
  // `count` is the number of tests the last fetch covered; null until the
  // first response, so a first batch of tests after an empty start is not
  // mistaken for already covered.
  const fetched = useRef<{ count: number | null; at: number }>({
    count: null,
    at: Date.now(),
  });
  // Bumped when a refetch fails, so a live invocation keeps retrying.
  const [failures, setFailures] = useState(0);
  const settled = data !== undefined || error !== undefined;
  const failed = data === undefined && error !== undefined;

  useEffect(() => {
    if (settled && fetched.current.count === null) {
      fetched.current.count = testCount;
    }
  }, [settled, testCount]);

  // biome-ignore lint/correctness/useExhaustiveDependencies: `failures` re-arms the retry after a failed refetch.
  useEffect(() => {
    if (!live || !settled) return;
    const covered = fetched.current.count ?? 0;
    if (!failed && testCount <= covered) return;
    const wait = Math.max(
      0,
      fetched.current.at + BASELINE_REFETCH_MS - Date.now(),
    );
    const timer = setTimeout(() => {
      fetched.current = { count: testCount, at: Date.now() };
      refetch().catch(() => setFailures((n) => n + 1));
    }, wait);
    return () => clearTimeout(timer);
  }, [live, settled, failed, testCount, refetch, failures]);

  const baselines = useMemo(() => {
    if (!data) return undefined;
    return new Map<string, Baseline>(
      data.invocationTestBaselines.map((b) => [b.testSummaryID, b]),
    );
  }, [data]);
  const state: BaselineState = baselines
    ? "ready"
    : failed
      ? "unavailable"
      : "loading";
  return { baselines, state, error: failed ? error : undefined };
}

interface Props {
  invocationId: string;
  /**
   * Rendered below the dashboard with the baselines once they are known, and
   * whether the invocation is live.
   */
  children?: (
    baselines: Map<string, Baseline> | undefined,
    live: boolean,
  ) => React.ReactNode;
  /**
   * Reloads what `children` shows. Called while the invocation is live when
   * its tests change, at most every TABLE_REFRESH_MS, and once when it stops
   * being live.
   */
  onTableRefresh?: () => void;
}

export const TestDashboard: React.FC<Props> = ({
  invocationId,
  children,
  onTableRefresh,
}) => {
  const navigate = useNavigate();
  const { data, loading, error, live } = useLiveQuery(
    INVOCATION_TEST_OVERVIEW,
    { invocationID: invocationId },
    isOverviewLive,
    { fetchPolicy: "no-cache" },
  );
  const overview = data?.invocationTestOverview;
  const tests = overview?.tests;
  // `data` keeps its identity while polls return the same tests.
  useLiveRefresh(live, data, onTableRefresh, TABLE_REFRESH_MS);
  const {
    baselines,
    state: baselineState,
    error: baselineError,
  } = useBaselines(invocationId, live, tests?.length ?? 0);

  const stats = useMemo(
    // A test without a result is running while the invocation is live, and
    // has no result otherwise (also when the invocation was abandoned).
    () => summarizeTests(tests ?? [], baselines, !live),
    [tests, baselines, live],
  );

  const onOpenTest = useCallback(
    (testSummaryID: string) =>
      navigate({
        to: "/bazel-invocations/$invocationID/tests/$testSummaryID",
        params: { invocationID: invocationId, testSummaryID },
      }),
    [navigate, invocationId],
  );

  const table = children?.(baselines, live);

  if (!data) {
    return (
      <Space orientation="vertical" size="middle" className={styles.dashboard}>
        {loading ? (
          <Skeleton active paragraph={{ rows: 6 }} />
        ) : (
          error && (
            <Alert
              type="warning"
              showIcon
              title="Could not load the test overview"
              description={error.message}
            />
          )
        )}
        {table}
      </Space>
    );
  }

  if (overview && live && stats.total === 0) {
    return (
      <Space orientation="vertical" size="middle" className={styles.dashboard}>
        <Empty
          description={
            <Space>
              No tests yet
              <Badge status="processing" text="Live" />
            </Space>
          }
        />
        {table}
      </Space>
    );
  }

  if (!overview || stats.total === 0) {
    return <Empty description="No tests in this invocation" />;
  }

  return (
    <Space orientation="vertical" size="middle" className={styles.dashboard}>
      <TestProgress stats={stats} live={live} />
      {baselineState === "unavailable" && (
        <Alert
          type="warning"
          showIcon
          title="Comparison with earlier runs is unavailable"
          description={`${baselineError?.message ?? "Baselines could not be loaded."}${live ? " Retrying while the invocation runs." : ""}`}
        />
      )}
      <TestKpis stats={stats} baselineState={baselineState} />
      <div className={styles.charts}>
        <Card title="Tests running over time">
          <Typography.Text type="secondary">
            Concurrent test executions and completed count
            {live ? " · grows live" : ""}
          </Typography.Text>
          <ConcurrencyChart
            tests={overview.tests}
            startedAt={overview.startedAt}
          />
        </Card>
        <Card title="This run vs usual">
          <Typography.Text type="secondary">
            Each dot is one test · execution time only, queue excluded · x is
            its median over earlier uncached runs · above the line is slower
          </Typography.Text>
          {baselineState === "ready" && (
            <VsUsualScatter rows={stats.rows} onOpenTest={onOpenTest} />
          )}
          {baselineState === "loading" && (
            <Skeleton active paragraph={{ rows: 8 }} />
          )}
          {baselineState === "unavailable" && (
            <Empty description="Baselines unavailable" />
          )}
        </Card>
      </div>
      <Card title="Unusual this run">
        <Typography.Paragraph type="secondary">
          Compared on execution time only (queue time is shown but not counted)
        </Typography.Paragraph>
        <BiggestChanges
          invocationId={invocationId}
          stats={stats}
          baselineState={baselineState}
          onOpenTest={onOpenTest}
        />
      </Card>
      {table}
    </Space>
  );
};
