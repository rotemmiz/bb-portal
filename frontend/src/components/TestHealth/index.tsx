import { useQuery } from "@apollo/client/react";
import { Alert, Empty, Input, Select, Skeleton, Space, Spin, Tabs } from "antd";
import type React from "react";
import { useEffect, useMemo, useState } from "react";
import z from "zod";
import { CrashingTests } from "./CrashingTests";
import {
  DEFAULT_WINDOW_DAYS,
  HealthScopeContext,
  LogScanningNotConfigured,
} from "./common";
import { ErrorsTab } from "./ErrorsTab";
import { FlakyTests } from "./FlakyTests";
import { HealthKpis } from "./HealthKpis";
import { TEST_HEALTH, unmaskTestHealth } from "./queries";
import { SharedProblems } from "./SharedProblems";
import { SlowTests } from "./SlowTests";
import styles from "./TestHealth.module.css";

export const HEALTH_TABS = [
  "shared",
  "slow",
  "flaky",
  "crashes",
  "errors",
] as const;
export type HealthTab = (typeof HEALTH_TABS)[number];

const MAX_WINDOW_DAYS = 90;
const WINDOW_OPTIONS = [7, 14, 30];

/** The search params that every test health page keeps. */
export const healthScopeSearchSchema = z.object({
  source: z.string().min(1).optional().catch(undefined),
  windowDays: z.coerce
    .number()
    .int()
    .min(1)
    .max(MAX_WINDOW_DAYS)
    .optional()
    .catch(undefined),
});

/** The search params of the test health overview, on top of the scope. */
export const testHealthOverviewSearchSchema = z.object({
  pathPrefix: z.string().min(1).optional().catch(undefined),
  tab: z.enum(HEALTH_TABS).optional().catch(undefined),
});

const testHealthSearchSchema = healthScopeSearchSchema.extend(
  testHealthOverviewSearchSchema.shape,
);
export type TestHealthSearch = z.infer<typeof testHealthSearchSchema>;

export const parseTestHealthSearch = (
  search: Record<string, unknown>,
): TestHealthSearch => testHealthSearchSchema.parse(search);

interface Props {
  search: TestHealthSearch;
  /** Merges `patch` into the search params; undefined removes a param. */
  onSearchChange: (patch: Partial<TestHealthSearch>) => void;
}

/**
 * Test health over a window of days: shared problems, slow, flaky and
 * crashing tests, and errors in test logs.
 */
export const TestHealthPage: React.FC<Props> = ({ search, onSearchChange }) => {
  const windowDays = search.windowDays ?? DEFAULT_WINDOW_DAYS;
  const { data, previousData, loading, error } = useQuery(TEST_HEALTH, {
    variables: {
      source: search.source,
      windowDays,
      pathPrefix: search.pathPrefix,
    },
    fetchPolicy: "cache-and-network",
  });
  const raw = (data ?? previousData)?.testHealth;
  const health = useMemo(() => raw && unmaskTestHealth(raw), [raw]);

  // The input is edited freely and applied on enter or search.
  const [prefix, setPrefix] = useState(search.pathPrefix ?? "");
  useEffect(() => setPrefix(search.pathPrefix ?? ""), [search.pathPrefix]);

  const source = search.source ?? health?.source ?? undefined;
  const scope = useMemo(
    () => ({ source: source ?? "", windowDays }),
    [source, windowDays],
  );

  const toolbar = (
    <div className={styles.toolbar}>
      <Select
        data-source-select
        aria-label="Build source"
        style={{ minWidth: 160 }}
        placeholder="Build source"
        value={source}
        options={(health?.sources ?? (source ? [source] : [])).map((s) => ({
          value: s,
          label: s,
        }))}
        onChange={(s: string) => onSearchChange({ source: s })}
      />
      <Select
        aria-label="Window"
        style={{ minWidth: 120 }}
        value={windowDays}
        options={[...new Set([...WINDOW_OPTIONS, windowDays])]
          .sort((a, b) => a - b)
          .map((d) => ({ value: d, label: `Last ${d} days` }))}
        onChange={(d: number) =>
          onSearchChange({
            windowDays: d === DEFAULT_WINDOW_DAYS ? undefined : d,
          })
        }
      />
      <span data-path-prefix className={styles.pathPrefix}>
        <Input.Search
          aria-label="Package path prefix"
          placeholder="Package path prefix, e.g. //app/foo"
          allowClear
          value={prefix}
          onChange={(e) => setPrefix(e.target.value)}
          onSearch={(v) =>
            onSearchChange({ pathPrefix: v.trim() || undefined })
          }
        />
      </span>
    </div>
  );

  if (!health) {
    return (
      <Space orientation="vertical" size="middle" className={styles.page}>
        {toolbar}
        {loading ? (
          <Skeleton active paragraph={{ rows: 8 }} />
        ) : (
          error && (
            <Alert
              type="warning"
              showIcon
              title="Could not load test health"
              description={error.message}
            />
          )
        )}
      </Space>
    );
  }

  if (!health.source) {
    return (
      <Space orientation="vertical" size="middle" className={styles.page}>
        {toolbar}
        <Empty
          description={`No test health data in the last ${windowDays} days. Test runs are summed up daily by the test health analyzer once it is configured.`}
        />
      </Space>
    );
  }

  const defaultTab: HealthTab = health.logScanning ? "shared" : "slow";
  const activeTab = search.tab ?? defaultTab;
  const logFindings = (node: React.ReactNode) =>
    health.logScanning ? node : <LogScanningNotConfigured />;
  // Counts are separated for screen readers, and left out of the log
  // tabs when there are no log findings to count. Lists are capped, so
  // totals are shown where the API has them.
  const count = (n: number, fromLogs = false) =>
    fromLogs && !health.logScanning ? null : (
      <span className={styles.tabCount}>
        <span className={styles.srOnly}>, </span>
        {n.toLocaleString("en-US")}
      </span>
    );

  return (
    <HealthScopeContext.Provider value={scope}>
      <Space orientation="vertical" size="middle" className={styles.page}>
        {toolbar}
        {error && (
          <Alert
            type="warning"
            showIcon
            title="Could not refresh test health"
            description={error.message}
          />
        )}
        {/* While other filters load, the shown data is the previous one. */}
        <Spin spinning={loading && !data} delay={200}>
          <HealthKpis health={health} windowDays={windowDays} />
          <Tabs
            activeKey={activeTab}
            onChange={(key) => onSearchChange({ tab: key as HealthTab })}
            items={[
              {
                key: "shared",
                label: (
                  <>
                    Shared problems{count(health.totals.sharedProblems, true)}
                  </>
                ),
                children: logFindings(
                  <SharedProblems problems={health.sharedProblems} />,
                ),
              },
              {
                key: "slow",
                label: <>Slow{count(health.slowest.length)}</>,
                children: (
                  <SlowTests
                    slowest={health.slowest}
                    slowedDown={health.slowedDown}
                  />
                ),
              },
              {
                key: "flaky",
                label: <>Flaky{count(health.totals.flakyLabels)}</>,
                children: <FlakyTests flaky={health.flaky} />,
              },
              {
                key: "crashes",
                label: <>Crashes{count(health.totals.crashingLabels)}</>,
                children: <CrashingTests crashing={health.crashing} />,
              },
              {
                key: "errors",
                label: (
                  <>
                    Errors &amp; bad exceptions
                    {count(health.testSpecificErrors.length, true)}
                  </>
                ),
                children: logFindings(
                  <ErrorsTab errors={health.testSpecificErrors} />,
                ),
              },
            ]}
          />
        </Spin>
      </Space>
    </HealthScopeContext.Provider>
  );
};
