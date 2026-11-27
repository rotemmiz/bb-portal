import { Tag } from "antd";
import type React from "react";
import { TestStatusTag } from "@/components/TestStatusTag";

interface Props {
  status: string | null | undefined;
  cached?: boolean;
  /**
   * Whether the run can still be in progress. An empty status is "running"
   * then, and "no result" otherwise (the same rule as the Tests dashboard).
   */
  inProgress: boolean;
}

/**
 * The result of a run. An empty status maps like `statusBucket` on the Tests
 * dashboard: running while in progress, otherwise no result.
 */
export const RunStatus: React.FC<Props> = ({
  status,
  cached = false,
  inProgress,
}) => {
  if (cached) return <Tag>CACHED</Tag>;
  // Other statuses keep their own tag, e.g. INCOMPLETE or NO_STATUS.
  if (status) return <TestStatusTag status={status} />;
  return inProgress ? (
    <Tag color="processing">Running</Tag>
  ) : (
    <Tag>No result</Tag>
  );
};
