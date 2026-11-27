import { Card, Skeleton, Typography } from "antd";
import type React from "react";
import { STATUS_COLORS } from "@/components/TestInsights/constants";
import {
  deltaRatio,
  formatCount as fmt,
  formatDelta,
  formatDurationMs,
} from "@/components/TestInsights/insights";
import type { BaselineState, TestSummaryStats } from "./summary";
import styles from "./TestDashboard.module.css";

const pct = (part: number, whole: number) =>
  whole > 0 ? `${Math.round((part / whole) * 100)}%` : "—";

interface TileProps {
  title: string;
  value: React.ReactNode;
  subtitle: React.ReactNode;
  color?: string;
  /** Data the value depends on: a skeleton while loading, "—" if missing. */
  state?: "loading" | "ready" | "unavailable";
  /** Subtitle shown when the data is unavailable. */
  unavailableText?: string;
}

export const KpiTile: React.FC<TileProps> = ({
  title,
  value,
  subtitle,
  color,
  state = "ready",
  unavailableText = "baselines unavailable",
}) => (
  <Card size="small" className={styles.kpi} data-kpi={title}>
    <Typography.Text type="secondary">{title}</Typography.Text>
    {state === "loading" ? (
      <Skeleton active title={false} paragraph={{ rows: 2 }} />
    ) : state === "unavailable" ? (
      <>
        <div className={styles.kpiValue} data-kpi-value>
          —
        </div>
        <Typography.Text
          type="secondary"
          className={styles.kpiSubtitle}
          data-kpi-subtitle
        >
          {unavailableText}
        </Typography.Text>
      </>
    ) : (
      <>
        <div className={styles.kpiValue} style={{ color }} data-kpi-value>
          {value}
        </div>
        <Typography.Text
          type="secondary"
          className={styles.kpiSubtitle}
          data-kpi-subtitle
        >
          {subtitle}
        </Typography.Text>
      </>
    )}
  </Card>
);

interface Props {
  stats: TestSummaryStats;
  baselineState: BaselineState;
}

const expectedText = (expected: number) =>
  `≈${fmt(Math.round(expected))} expected from normal variation`;

export const TestKpis: React.FC<Props> = ({ stats, baselineState }) => {
  const { total, done, counts } = stats;
  const timeDelta = deltaRatio(stats.sumThisMs, stats.sumUsualMs);
  let timeColor: string | undefined;
  if (timeDelta !== null && timeDelta > 0.05) timeColor = STATUS_COLORS.FAILED;
  if (timeDelta !== null && timeDelta < -0.05) timeColor = STATUS_COLORS.PASSED;
  return (
    <div className={styles.kpis}>
      <KpiTile
        title="Done"
        value={pct(done, total)}
        subtitle={`${fmt(done)} of ${fmt(total)}`}
      />
      <KpiTile
        title="Flaky"
        value={fmt(counts.flaky)}
        subtitle="passed only on retry"
        color={counts.flaky > 0 ? STATUS_COLORS.FLAKY : undefined}
      />
      <KpiTile
        title="Failed"
        value={fmt(counts.failed)}
        subtitle="failed or timed out"
        color={counts.failed > 0 ? STATUS_COLORS.FAILED : undefined}
      />
      {/*
        Single runs of a test vary a lot for environmental reasons, so most
        of these flags are expected noise. The values are not coloured: how
        far the count is above the expected one also varies between builds.
      */}
      <KpiTile
        title="Unusually slow"
        value={fmt(stats.slower)}
        subtitle={expectedText(stats.expectedSlower)}
        state={baselineState}
      />
      <KpiTile
        title="Unusually fast"
        value={fmt(stats.faster)}
        subtitle={expectedText(stats.expectedFaster)}
        state={baselineState}
      />
      <KpiTile
        title="Test time vs usual"
        value={formatDelta(timeDelta)}
        subtitle={`${formatDurationMs(stats.sumThisMs)} vs ${formatDurationMs(stats.sumUsualMs)}`}
        color={timeColor}
        state={baselineState}
      />
      <KpiTile
        title="Cache hits"
        value={pct(counts.cached, total)}
        subtitle={`${fmt(counts.cached)} of ${fmt(total)} tests`}
      />
    </div>
  );
};
