import { Badge, Flex, Tooltip, Typography, theme } from "antd";
import type React from "react";
import { STATUS_COLORS } from "@/components/TestInsights/constants";
import {
  formatCount as fmt,
  type StatusBucket,
} from "@/components/TestInsights/insights";
import type { TestSummaryStats } from "./summary";
import styles from "./TestDashboard.module.css";

const SEGMENTS: { bucket: StatusBucket; label: string; color: string }[] = [
  { bucket: "passed", label: "passed", color: STATUS_COLORS.PASSED },
  { bucket: "flaky", label: "flaky", color: STATUS_COLORS.FLAKY },
  { bucket: "failed", label: "failed", color: STATUS_COLORS.FAILED },
  { bucket: "cached", label: "cached", color: STATUS_COLORS.CACHED },
  { bucket: "running", label: "running", color: STATUS_COLORS.RUNNING },
  { bucket: "noResult", label: "no result", color: STATUS_COLORS.NO_RESULT },
];

interface Props {
  stats: TestSummaryStats;
  live: boolean;
}

export const TestProgress: React.FC<Props> = ({ stats, live }) => {
  const { token } = theme.useToken();
  const { total, done, counts } = stats;
  const parts = [
    `${fmt(done)} / ${fmt(total)} done`,
    ...SEGMENTS.filter(
      (s) => s.bucket !== "noResult" || counts.noResult > 0,
    ).map((s) => `${fmt(counts[s.bucket])} ${s.label}`),
  ];
  return (
    <div>
      <div
        className={styles.progressBar}
        style={{ background: token.colorFillSecondary }}
      >
        {SEGMENTS.map((s) =>
          counts[s.bucket] > 0 ? (
            <Tooltip
              key={s.bucket}
              title={`${fmt(counts[s.bucket])} ${s.label}`}
            >
              <span
                style={{
                  width: `${(counts[s.bucket] / total) * 100}%`,
                  background: s.color,
                }}
              />
            </Tooltip>
          ) : null,
        )}
      </div>
      <Flex gap="middle" align="center" wrap>
        <Typography.Text type="secondary">{parts.join(" · ")}</Typography.Text>
        {live && <Badge status="processing" text="Live" />}
      </Flex>
    </div>
  );
};
