import { DownOutlined, RightOutlined } from "@ant-design/icons";
import { Link } from "@tanstack/react-router";
import { Button, Empty, Tag, Tooltip, Typography } from "antd";
import type React from "react";
import { createContext, useContext } from "react";
import { Sparkline } from "@/components/TestDashboard/Sparkline";
import type { DailyPoint, HealthFingerprint } from "./queries";
import styles from "./TestHealth.module.css";

export const DEFAULT_WINDOW_DAYS = 14;

/** The source and window that links to other health pages keep. */
export interface HealthScope {
  source: string;
  windowDays: number;
}

export const HealthScopeContext = createContext<HealthScope>({
  source: "",
  windowDays: DEFAULT_WINDOW_DAYS,
});

export const useHealthScope = () => useContext(HealthScopeContext);

/**
 * The $label path param of the health page of `label`. The router encodes
 * params once more, so the URL holds the label encoded twice, e.g.
 * /tests/health/%252F%252Fapp%252Ffoo%253Afoo_test. Encoded once, the
 * slashes of a label are decoded by HTTP servers before routing, and a
 * Go ServeMux redirects the resulting "//" to a cleaned path that no longer
 * holds the label.
 */
export const labelParam = (label: string) => encodeURIComponent(label);

/** The label of a $label path param; also accepts a label encoded once. */
export function labelFromParam(param: string): string {
  try {
    return decodeURIComponent(param);
  } catch {
    return param;
  }
}

/** A label linking to its health page, in the current source and window. */
export const LabelLink: React.FC<{ label: string }> = ({ label }) => {
  const { source, windowDays } = useHealthScope();
  return (
    <Link
      to="/tests/health/$label"
      params={{ label: labelParam(label) }}
      search={{ source: source || undefined, windowDays }}
      className={styles.label}
    >
      {label}
    </Link>
  );
};

interface ExpandIconProps<T> {
  expanded: boolean;
  record: T;
  onExpand: (record: T, e: React.MouseEvent<HTMLElement>) => void;
}

/** The expand button of a table row that opens its details. */
export function ExpandIcon<T>({
  expanded,
  record,
  onExpand,
}: ExpandIconProps<T>) {
  return (
    <Button
      type="text"
      size="small"
      data-expand-row
      aria-expanded={expanded}
      aria-label={expanded ? "Hide details" : "Show details"}
      icon={expanded ? <DownOutlined /> : <RightOutlined />}
      onClick={(e) => onExpand(record, e)}
    />
  );
}

/** The type or message of a fingerprint, with its bug and shared tags. */
export const ProblemCell: React.FC<{
  fingerprint: HealthFingerprint;
  shared?: boolean;
}> = ({ fingerprint: f, shared }) => (
  <div className={styles.problem}>
    <span>
      {f.bad && (
        <Tooltip title="This exception type almost always means a programming bug">
          <Tag color="red">Bug</Tag>
        </Tooltip>
      )}
      {shared && (
        <Tooltip title="Seen in many tests: a problem of the shared test setup, fixed once for all of them">
          <Tag color="purple">Shared</Tag>
        </Tooltip>
      )}
      <Typography.Text strong>{f.exceptionType || f.kind}</Typography.Text>
    </span>
    <span className={styles.message}>{f.message}</span>
  </div>
);

/** Daily median durations, coloured by days with failures or flakes. */
export const DailySparkline: React.FC<{ daily: DailyPoint[] }> = ({
  daily,
}) => (
  <Sparkline
    label="Daily median durations; flaky and failing days are coloured"
    current={null}
    recent={daily.map((d) => ({
      durationMs: d.medianMs ?? 0,
      status:
        d.failed > 0 || d.crashes > 0
          ? "FAILED"
          : d.flaky > 0
            ? "FLAKY"
            : "PASSED",
    }))}
  />
);

/** Shown instead of log findings when logs are not scanned. */
export const LogScanningNotConfigured: React.FC = () => (
  <Empty
    image={Empty.PRESENTED_IMAGE_SIMPLE}
    description={
      <>
        <Typography.Paragraph strong>
          Log scanning is not configured
        </Typography.Paragraph>
        <Typography.Paragraph type="secondary">
          Errors and exceptions come from scanning test logs. Configure log
          scanning in the test health section of the portal configuration to see
          them.
        </Typography.Paragraph>
      </>
    }
  />
);

/** A date in the window, e.g. 2026-11-27 (UTC, like the daily rollups). */
export const formatDay = (t: string) => new Date(t).toISOString().slice(0, 10);
