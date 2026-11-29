import type React from "react";
import dashboardStyles from "@/components/TestDashboard/TestDashboard.module.css";
import { KpiTile } from "@/components/TestDashboard/TestKpis";
import { STATUS_COLORS } from "@/components/TestInsights/constants";
import {
  formatCount as fmt,
  formatDurationMs,
} from "@/components/TestInsights/insights";
import type { TestHealthData } from "./queries";

interface Props {
  health: TestHealthData;
  windowDays: number;
}

const NOT_SCANNED = "logs of this source are not scanned";

/** The totals of the window, one tile each. */
export const HealthKpis: React.FC<Props> = ({ health, windowDays }) => {
  const { totals, logScanning } = health;
  const logState = logScanning ? "ready" : "unavailable";
  return (
    <div className={dashboardStyles.kpis}>
      <KpiTile
        title="Test time"
        value={formatDurationMs(totals.testTimeMs)}
        subtitle={`${fmt(totals.labels)} tests · last ${windowDays} days`}
      />
      <KpiTile
        title="Flaky tests"
        value={fmt(totals.flakyLabels)}
        subtitle="with flaky days"
        color={totals.flakyLabels > 0 ? STATUS_COLORS.FLAKY : undefined}
      />
      <KpiTile
        title="Crashing tests"
        value={fmt(totals.crashingLabels)}
        subtitle="timeouts, exit codes or crash markers"
        color={totals.crashingLabels > 0 ? STATUS_COLORS.FAILED : undefined}
      />
      <KpiTile
        title="Shared problems"
        value={fmt(totals.sharedProblems)}
        subtitle="errors seen in many tests"
        state={logState}
        unavailableText={NOT_SCANNED}
      />
      <KpiTile
        title="Tests with bug exceptions"
        value={fmt(totals.labelsWithBadExceptions)}
        subtitle="exceptions that mean a bug"
        color={
          totals.labelsWithBadExceptions > 0 ? STATUS_COLORS.FAILED : undefined
        }
        state={logState}
        unavailableText={NOT_SCANNED}
      />
    </div>
  );
};
