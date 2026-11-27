import { shouldPollInvocation } from "@/utils/shouldPollInvocation";

export interface InvocationLiveness {
  bepCompleted?: boolean | null;
  exitCodeName?: string | null;
  connectionMetadata?: { timeSinceLastConnectionMillis: number } | null;
}

/**
 * Whether an invocation can still change: it has not completed, and its
 * build tool is still connected (or was until recently), the same rule as
 * the invocation pages. An unknown invocation is not live.
 */
export const isInvocationLive = (
  invocation: InvocationLiveness | null | undefined,
): boolean =>
  !!invocation && !invocation.bepCompleted && shouldPollInvocation(invocation);
