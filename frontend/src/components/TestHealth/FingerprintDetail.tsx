import { CopyOutlined } from "@ant-design/icons";
import { Link } from "@tanstack/react-router";
import { Button, Descriptions, Input, message, Space, Typography } from "antd";
import type React from "react";
import { useState } from "react";
import { formatCount as fmt } from "@/components/TestInsights/insights";
import { formatDay, LabelLink, useHealthScope } from "./common";
import { copyAsTask } from "./copyAsTask";
import type { HealthFingerprint } from "./queries";
import styles from "./TestHealth.module.css";

/** Writes `text` to the clipboard; false when there is none or it failed. */
export async function writeClipboard(text: string): Promise<boolean> {
  try {
    if (!navigator.clipboard?.writeText) return false;
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    return false;
  }
}

interface Props {
  fingerprint: HealthFingerprint;
  /** The label it was seen in; absent for a shared problem. */
  label?: string;
  /** Runs of `label` (or of all labels) whose log contained it. */
  runsWith: number;
  /** Occurrences in those runs. */
  occurrences: number;
}

/**
 * The details of one finding: what it is, where and how often it was seen,
 * a log excerpt, an example invocation, and a button that copies it as a
 * task.
 */
export const FingerprintDetail: React.FC<Props> = ({
  fingerprint: f,
  label,
  runsWith,
  occurrences,
}) => {
  const { source, windowDays } = useHealthScope();
  const [messageApi, contextHolder] = message.useMessage();
  // The task, when it could not be copied: shown to copy by hand.
  const [manualTask, setManualTask] = useState<string | null>(null);

  const onCopy = async () => {
    const task = copyAsTask({
      label,
      fingerprint: f,
      runsWith,
      occurrences,
      source,
      windowDays,
      portalUrl: window.location.origin,
    });
    if (await writeClipboard(task)) {
      setManualTask(null);
      messageApi.success("Task copied to the clipboard");
    } else {
      setManualTask(task);
      messageApi.info("The clipboard is not available: copy the task below");
    }
  };

  const labels = label ? [label] : f.exampleLabels;
  return (
    <Space orientation="vertical" size="small" style={{ width: "100%" }}>
      {contextHolder}
      <Descriptions
        size="small"
        column={{ xs: 1, md: 2, xl: 3 }}
        items={[
          { key: "kind", label: "Kind", children: f.kind },
          ...(f.exceptionType
            ? [
                {
                  key: "type",
                  label: "Type",
                  children: (
                    <Typography.Text code>{f.exceptionType}</Typography.Text>
                  ),
                },
              ]
            : []),
          ...(f.topFrame
            ? [
                {
                  key: "frame",
                  label: "Top frame",
                  children: (
                    <Typography.Text code>{f.topFrame}</Typography.Text>
                  ),
                },
              ]
            : []),
          { key: "runs", label: "Runs with it", children: fmt(runsWith) },
          {
            key: "occurrences",
            label: "Occurrences",
            children: fmt(occurrences),
          },
          ...(label
            ? []
            : [{ key: "tests", label: "Tests", children: fmt(f.targets) }]),
          ...(f.retryLines > 0
            ? [
                {
                  key: "retries",
                  label: "Retry lines",
                  children: fmt(f.retryLines),
                },
              ]
            : []),
          {
            key: "seen",
            label: "Seen",
            children: `${formatDay(f.firstSeen)} – ${formatDay(f.lastSeen)}`,
          },
        ]}
      />
      <Typography.Text type="secondary">Excerpt</Typography.Text>
      <pre className={styles.excerpt}>{f.excerpt}</pre>
      <div className={styles.links}>
        {f.exampleInvocationID && (
          <Link
            to="/bazel-invocations/$invocationID"
            params={{ invocationID: f.exampleInvocationID }}
          >
            Example invocation
          </Link>
        )}
        {labels.length > 0 && (
          <span>
            {label ? "Test: " : "For example in: "}
            <Space size="middle" wrap>
              {labels.map((l) => (
                <LabelLink key={l} label={l} />
              ))}
            </Space>
          </span>
        )}
      </div>
      <Space>
        <Button icon={<CopyOutlined />} onClick={onCopy}>
          Copy as task
        </Button>
        <Typography.Text type="secondary">
          A Markdown brief for a person or an agent to fix it
        </Typography.Text>
      </Space>
      {manualTask && (
        <Input.TextArea
          aria-label="Task to copy"
          className={styles.taskText}
          readOnly
          autoSize={{ minRows: 6, maxRows: 20 }}
          value={manualTask}
          onFocus={(e) => e.currentTarget.select()}
        />
      )}
    </Space>
  );
};
