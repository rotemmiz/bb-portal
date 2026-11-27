import { Badge, Descriptions, Tag, Typography } from "antd";
import type React from "react";
import {
  CacheLocationTag,
  cacheLocationFromTestResults,
} from "@/components/CacheLocationTag";
import { formatDurationMs } from "@/components/TestInsights/insights";
import { RunStatus } from "@/components/TestInsights/RunStatus";
import type {
  InvocationTestResultDetailsFragment,
  InvocationTestSummaryDetailsFragment,
} from "@/graphql/__generated__/graphql";
import styles from "./TestSummary.module.css";

const distinct = (values: (string | null | undefined)[]) => [
  ...new Set(values.filter((v): v is string => !!v)),
];

const orDash = (n: number | null | undefined) => (n == null ? "-" : n);

interface Props {
  summary: InvocationTestSummaryDetailsFragment;
  testResults: InvocationTestResultDetailsFragment[];
  live: boolean;
}

/** Label, status tags and the test summary's own numbers. */
export const TestSummaryHeader: React.FC<Props> = ({
  summary,
  testResults,
  live,
}) => {
  const target = summary.invocationTarget.target;
  const hostnames = distinct(testResults.map((r) => r.hostname));
  const strategies = distinct(testResults.map((r) => r.strategy));
  const maxAttempt = Math.max(0, ...testResults.map((r) => r.attempt));

  return (
    <div>
      <Typography.Title level={2} className={styles.title} copyable>
        {target.label}
      </Typography.Title>
      <div className={styles.meta}>
        <RunStatus status={summary.overallStatus} inProgress={live} />
        <Tag>{Math.max(1, summary.shardCount ?? 0)} shards</Tag>
        {maxAttempt > 0 && <Tag>{maxAttempt} attempts max</Tag>}
        {strategies.length > 0 && <Tag>strategy {strategies.join(", ")}</Tag>}
        {hostnames.length > 0 && (
          <Tag title={hostnames.join(", ")}>
            {hostnames.length === 1
              ? `host ${hostnames[0]}`
              : `${hostnames.length} hosts: ${hostnames.join(", ")}`}
          </Tag>
        )}
        {live && <Badge status="processing" text="Live" />}
      </div>
      <Descriptions
        size="small"
        className={styles.facts}
        column={{ xs: 1, sm: 2, md: 3, lg: 4, xl: 6, xxl: 6 }}
        items={[
          {
            key: "instance",
            label: "Instance Name",
            children: target.instanceName.name || "-",
          },
          {
            key: "kind",
            label: "Target Kind",
            children: target.targetKind || "-",
          },
          {
            key: "aspect",
            label: "Target Aspect",
            children: target.aspect || "-",
          },
          {
            key: "cached",
            label: "Cached",
            children: (
              <CacheLocationTag
                cacheLocation={cacheLocationFromTestResults(testResults)}
              />
            ),
          },
          {
            key: "duration",
            label: "Total duration",
            children:
              summary.totalRunDurationInMs == null
                ? "-"
                : formatDurationMs(summary.totalRunDurationInMs),
          },
          {
            key: "totalRunCount",
            label: "Total run count",
            children: orDash(summary.totalRunCount),
          },
          { key: "runs", label: "Runs", children: orDash(summary.runCount) },
          {
            key: "attempts",
            label: "Attempts",
            children: orDash(summary.attemptCount),
          },
          {
            key: "shards",
            label: "Shards",
            children: orDash(summary.shardCount),
          },
          {
            key: "cachedRuns",
            label: "Runs cached",
            children: orDash(summary.totalNumCached),
          },
        ]}
      />
    </div>
  );
};
