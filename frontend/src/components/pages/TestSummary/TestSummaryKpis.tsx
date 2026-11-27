import type React from "react";
import { KpiTile } from "@/components/TestDashboard/TestKpis";
import { STATUS_COLORS } from "@/components/TestInsights/constants";
import {
  classify,
  deltaRatio,
  formatDelta,
  formatDurationMs,
} from "@/components/TestInsights/insights";
import {
  type Attempt,
  attemptLabel,
  type HistoryStats,
  type Usual,
  unusualRunsText,
} from "./detail";
import styles from "./TestSummary.module.css";

const pct = (part: number, whole: number) =>
  whole > 0 ? `${Math.round((part / whole) * 100)}%` : "—";

type HistoryState = "loading" | "ready" | "unavailable";

interface Props {
  durationMs: number | null;
  cached: boolean;
  usual: Usual | undefined;
  stats: HistoryStats | undefined;
  historyState: HistoryState;
  attempts: Attempt[];
  runs: number;
}

export const TestSummaryKpis: React.FC<Props> = ({
  durationMs,
  cached,
  usual,
  stats,
  historyState,
  attempts,
  runs,
}) => {
  const change = classify(durationMs, usual, cached);
  const usualText = `usual ${formatDurationMs(usual?.medianMs ?? null)}`;
  let vsUsual = formatDelta(deltaRatio(durationMs, usual?.medianMs ?? null));
  if (cached || change === "none") vsUsual = "—";
  let vsUsualSubtitle = `${formatDurationMs(durationMs)} · ${usualText}`;
  if (cached) vsUsualSubtitle = "served from cache · not compared";
  else if (usual && usual.medianMs === null) {
    vsUsualSubtitle = `${formatDurationMs(durationMs)} · ${usual.runCount} earlier runs, too few to compare`;
  } else if (usual && (change === "slower" || change === "faster")) {
    const unusual = unusualRunsText(durationMs, usual);
    if (unusual) vsUsualSubtitle += ` · ${unusual}`;
  }

  const slowest = attempts.reduce<Attempt | undefined>(
    (max, a) => ((a.durationMs ?? -1) > (max?.durationMs ?? -1) ? a : max),
    undefined,
  );
  const queues = attempts.flatMap((a) =>
    a.breakdown ? [{ a, ms: a.breakdown.queue }] : [],
  );
  const maxQueue = queues.reduce<(typeof queues)[number] | undefined>(
    (max, q) => (q.ms > (max?.ms ?? -1) ? q : max),
    undefined,
  );

  return (
    <div className={styles.kpis}>
      <KpiTile
        title="This run vs usual"
        value={vsUsual}
        subtitle={vsUsualSubtitle}
        color={
          change === "slower"
            ? STATUS_COLORS.FAILED
            : change === "faster"
              ? STATUS_COLORS.PASSED
              : undefined
        }
        state={historyState}
        unavailableText="history unavailable"
      />
      <KpiTile
        title="Runs in the last 7 days"
        value={stats ? stats.runs.toLocaleString("en-US") : "—"}
        subtitle={`${stats?.cached ?? 0} served from cache`}
        state={historyState}
        unavailableText="history unavailable"
      />
      <KpiTile
        title="Flaky rate"
        value={stats ? pct(stats.flaky, stats.decided) : "—"}
        subtitle={`${stats?.flaky ?? 0} of ${stats?.decided ?? 0} runs`}
        color={stats?.flaky ? STATUS_COLORS.FLAKY : undefined}
        state={historyState}
        unavailableText="history unavailable"
      />
      <KpiTile
        title="Failure rate"
        value={stats ? pct(stats.failed, stats.decided) : "—"}
        subtitle={`${stats?.failed ?? 0} of ${stats?.decided ?? 0} runs failed or timed out`}
        color={stats?.failed ? STATUS_COLORS.FAILED : undefined}
        state={historyState}
        unavailableText="history unavailable"
      />
      <KpiTile
        title="Slowest attempt"
        value={formatDurationMs(slowest?.durationMs ?? null)}
        subtitle={
          slowest ? `${attemptLabel(slowest, runs)} · ${slowest.status}` : "—"
        }
        color={
          slowest && slowest.status !== "PASSED"
            ? STATUS_COLORS.FAILED
            : undefined
        }
      />
      <KpiTile
        title="Max queue time"
        value={formatDurationMs(maxQueue?.ms ?? null)}
        subtitle={
          maxQueue
            ? `${attemptLabel(maxQueue.a, runs)} · not in execution time`
            : "no timing breakdown"
        }
      />
    </div>
  );
};
