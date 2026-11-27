import { ExperimentFilled } from "@ant-design/icons";
import { useQuery } from "@apollo/client/react";
import { useNavigate } from "@tanstack/react-router";
import { Alert, Card, Empty, Skeleton, Space, Typography } from "antd";
import type React from "react";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { LinkButton } from "@/components/LinkButton";
import { CasGqlFileViewer } from "@/components/LogViewer/casGqlFileViewer";
import { PortalCard } from "@/components/PortalCard";
import { isInvocationLive } from "@/components/TestInsights/liveness";
import { useLiveQuery } from "@/components/TestInsights/useLiveQuery";
import { getFragmentData } from "@/graphql/__generated__";
import type {
  GetTestSummaryQuery,
  InvocationTestSummaryDetailsFragment,
} from "@/graphql/__generated__/graphql";
import { FILE_DETAILS_FRAGMENT } from "@/types/GraphqlFileFragment";
import {
  type Attempt,
  attemptLabel,
  defaultAttempt,
  type HistoryPoint,
  historyStats,
  toAttempts,
  usualDuration,
} from "./detail";
import { HistoryChart } from "./HistoryChart";
import { OutputFilesTable } from "./OutputFilesTable";
import {
  GET_TEST_SUMMARY,
  INVOCATION_TEST_RESULT_DETAILS_FRAGMENT,
  INVOCATION_TEST_SUMMARY_DETAILS_FRAGMENT,
  TEST_SHARD_HISTORY,
  TEST_TARGET_HISTORY,
} from "./queries";
import { RunsTable } from "./RunsTable";
import { ShardSpreadChart } from "./ShardSpreadChart";
import { ShardTiles } from "./ShardTiles";
import styles from "./TestSummary.module.css";
import { TestSummaryHeader } from "./TestSummaryHeader";
import { TestSummaryKpis } from "./TestSummaryKpis";
import { TimeBreakdownChart } from "./TimeBreakdownChart";

const TEST_LOG_FILE_NAME = "test.log";

type SummaryRef = NonNullable<GetTestSummaryQuery["getTestSummary"]>;

// An unknown invocation or test summary is not live: it would never finish.
// The Tests dashboard applies the same rule.
export const isTestSummaryLive = (d: GetTestSummaryQuery | undefined) =>
  !!d?.getTestSummary && isInvocationLive(d.getBazelInvocation);

interface Props {
  invocationId: string;
  testSummaryId: string;
  /**
   * Called while rendering when the test summary does not exist (or is not
   * visible); the route throws its not-found error from it.
   */
  onNotFound: (details?: string) => never;
}

export const TestSummaryPage: React.FC<Props> = ({
  invocationId,
  testSummaryId,
  onNotFound,
}) => {
  // errorPolicy "all": a missing test summary comes back as a null field
  // next to a resolver error, which must read as "not found", not as a
  // failed request.
  const { data, error, live } = useLiveQuery(
    GET_TEST_SUMMARY,
    { invocationID: invocationId, testSummaryID: testSummaryId },
    isTestSummaryLive,
    { errorPolicy: "all" },
  );
  // Once shown, a summary stays on screen if a later poll loses it.
  const shown = useRef<{ id: string; summary: SummaryRef } | undefined>(
    undefined,
  );
  if (data?.getTestSummary) {
    shown.current = { id: testSummaryId, summary: data.getTestSummary };
  }
  const summaryRef =
    data?.getTestSummary ??
    (shown.current?.id === testSummaryId ? shown.current.summary : undefined);

  if (!data) {
    return error ? (
      <Alert
        type="error"
        showIcon
        title="Could not load the test"
        description={error.message}
      />
    ) : (
      <Skeleton active paragraph={{ rows: 10 }} />
    );
  }
  if (!summaryRef) {
    return onNotFound(error?.message);
  }
  return (
    <TestDetail
      invocationId={invocationId}
      summary={getFragmentData(
        INVOCATION_TEST_SUMMARY_DETAILS_FRAGMENT,
        summaryRef,
      )}
      invocationStartedAt={data.getBazelInvocation?.startedAt ?? null}
      live={live}
    />
  );
};

interface DetailProps {
  invocationId: string;
  summary: InvocationTestSummaryDetailsFragment;
  invocationStartedAt: string | null;
  live: boolean;
}

const TestDetail: React.FC<DetailProps> = ({
  invocationId,
  summary,
  invocationStartedAt,
  live,
}) => {
  const navigate = useNavigate();
  const target = summary.invocationTarget.target;
  const historyVars = { targetID: target.id, invocationID: invocationId };
  // While this run is live its own point in the history changes too.
  const history = useLiveQuery(TEST_TARGET_HISTORY, historyVars, () => live, {
    fetchPolicy: "no-cache",
  });
  const shardHistory = useQuery(TEST_SHARD_HISTORY, {
    variables: historyVars,
    fetchPolicy: "no-cache",
  });

  // Polling stops as soon as the invocation finishes; fetch the history once
  // more so the final result of this run shows up in it.
  const wasLive = useRef(live);
  const refetchHistory = history.refetch;
  const refetchShards = shardHistory.refetch;
  useEffect(() => {
    if (wasLive.current && !live) {
      refetchHistory().catch(() => {});
      refetchShards().catch(() => {});
    }
    wasLive.current = live;
  }, [live, refetchHistory, refetchShards]);

  const testResults = useMemo(
    () =>
      summary.testResults?.map((tr) =>
        getFragmentData(INVOCATION_TEST_RESULT_DETAILS_FRAGMENT, tr),
      ) ?? [],
    [summary.testResults],
  );
  const attempts = useMemo(() => toAttempts(testResults), [testResults]);
  const runs = Math.max(1, ...attempts.map((a) => a.run));

  const points = history.data?.testTargetHistory;
  const thisPoint = points?.find((p) => p.testSummaryID === summary.id);
  const thisStartMs = new Date(
    thisPoint?.startedAt ??
      invocationStartedAt ??
      summary.firstStartTime ??
      Date.now(),
  ).getTime();
  const usual = useMemo(
    () => (points ? usualDuration(points, thisStartMs) : undefined),
    [points, thisStartMs],
  );
  const stats = useMemo(
    () => (points ? historyStats(points) : undefined),
    [points],
  );
  const historyState = points
    ? "ready"
    : history.error
      ? "unavailable"
      : "loading";

  const [selectedId, setSelectedId] = useState<string>();
  const selected =
    attempts.find((a) => a.id === selectedId) ?? defaultAttempt(attempts);

  const onOpenRun = useCallback(
    (p: HistoryPoint) =>
      navigate({
        to: "/bazel-invocations/$invocationID/tests/$testSummaryID",
        params: {
          invocationID: p.invocationID,
          testSummaryID: p.testSummaryID,
        },
      }),
    [navigate],
  );

  const cached =
    (summary.totalRunCount ?? 0) > 0 &&
    (summary.totalNumCached ?? 0) >= (summary.totalRunCount ?? 0);

  return (
    <PortalCard
      icon={<ExperimentFilled />}
      titleBits={["Test Summary"]}
      extraBits={[
        <LinkButton
          key="button-to-test-overview"
          buttonType="primary"
          to="/targets/$targetID/tests"
          params={{ targetID: target.id }}
        >
          Test Overview
        </LinkButton>,
      ]}
    >
      <Space orientation="vertical" size="middle" className={styles.page}>
        <TestSummaryHeader
          summary={summary}
          testResults={testResults}
          live={live}
        />

        <TestSummaryKpis
          durationMs={summary.totalRunDurationInMs ?? null}
          cached={cached}
          usual={usual}
          stats={stats}
          historyState={historyState}
          attempts={attempts}
          runs={runs}
        />

        <Card title="History · every run in the last 7 days">
          <Typography.Paragraph type="secondary">
            Execution time per invocation, queue excluded · colour = result · ◇
            = cached · pin = this run · faded = later runs · scroll to zoom ·
            click a point to open that invocation
          </Typography.Paragraph>
          {points && (
            <HistoryChart
              points={points}
              thisId={summary.id}
              thisStartMs={thisStartMs}
              usualMs={usual?.medianMs ?? null}
              live={live}
              onOpen={onOpenRun}
            />
          )}
          {historyState === "loading" && (
            <Skeleton active paragraph={{ rows: 8 }} />
          )}
          {historyState === "unavailable" && (
            <Alert
              type="warning"
              showIcon
              title="History is unavailable"
              description={history.error?.message}
            />
          )}
        </Card>

        <div className={styles.split}>
          <Card title="Shards in this run">
            <Typography.Text type="secondary">
              Each shard with its attempts · click an attempt to see its log
            </Typography.Text>
            {attempts.length > 0 ? (
              <ShardTiles
                attempts={attempts}
                runs={runs}
                selectedId={selected?.id}
                onSelect={setSelectedId}
              />
            ) : (
              <Empty
                description={live ? "No attempts finished yet" : "No attempts"}
              />
            )}
          </Card>
          <Card title="Where the time went">
            <Typography.Text type="secondary">
              Bazel's timing breakdown per attempt
            </Typography.Text>
            <TimeBreakdownChart attempts={attempts} runs={runs} />
          </Card>
        </div>

        {selected && <AttemptLog attempt={selected} runs={runs} />}

        <Card title="Shard durations: this run vs all runs in the last 7 days">
          <Typography.Paragraph type="secondary">
            Box = spread of each shard's passed attempts over uncached runs ·
            dot = this run's attempts
          </Typography.Paragraph>
          {shardHistory.data ? (
            <ShardSpreadChart
              history={shardHistory.data.testShardHistory}
              attempts={attempts}
            />
          ) : shardHistory.error ? (
            <Alert
              type="warning"
              showIcon
              title="Shard history is unavailable"
              description={shardHistory.error.message}
            />
          ) : (
            <Skeleton active paragraph={{ rows: 6 }} />
          )}
        </Card>

        <Card title="Runs of this test">
          <Typography.Paragraph type="secondary">
            Every run in the last 7 days, before and after this one · each row
            opens this test in that invocation
          </Typography.Paragraph>
          {points ? (
            <RunsTable
              points={points}
              thisId={summary.id}
              thisStartMs={thisStartMs}
              usual={usual}
              live={live}
            />
          ) : historyState === "loading" ? (
            <Skeleton active paragraph={{ rows: 6 }} />
          ) : (
            <Empty description="History is unavailable" />
          )}
        </Card>

        <Card title={"Test results and outputs"}>
          <OutputFilesTable testResults={testResults} />
        </Card>
      </Space>
    </PortalCard>
  );
};

const AttemptLog: React.FC<{ attempt: Attempt; runs: number }> = ({
  attempt,
  runs,
}) => {
  const logFile = useMemo(() => {
    for (const fragment of attempt.result.testActionOutput ?? []) {
      const file = getFragmentData(FILE_DETAILS_FRAGMENT, fragment);
      if (file.filePath.path === TEST_LOG_FILE_NAME) return file;
    }
    return undefined;
  }, [attempt]);
  const title = `Test log · ${attemptLabel(attempt, runs)} · ${attempt.status || "no result"}`;
  const details = attempt.result.statusDetails;
  return (
    <Space orientation="vertical" size="small" className={styles.page}>
      {details && (
        <Alert
          type="info"
          showIcon
          title="Status details"
          description={details}
        />
      )}
      {logFile ? (
        <CasGqlFileViewer
          key={attempt.id}
          file={logFile}
          title={title}
          fileName={TEST_LOG_FILE_NAME}
        />
      ) : (
        <Card title={title}>
          <Empty description="This attempt has no test.log" />
        </Card>
      )}
    </Space>
  );
};
