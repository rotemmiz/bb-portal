import type { HealthFingerprint } from "./queries";

// The same encoding as labelParam in common.tsx, which imports React.
const labelPath = (label: string) =>
  encodeURIComponent(encodeURIComponent(label));

export type { HealthFingerprint };

export interface CopyAsTaskInput {
  /** The label the fingerprint was seen in; absent for a shared problem. */
  label?: string;
  fingerprint: HealthFingerprint;
  /** Runs whose log contained the fingerprint. */
  runsWith: number;
  /** Occurrences in those runs; defaults to the fingerprint's total. */
  occurrences?: number;
  source: string;
  windowDays: number;
  /** The portal's origin, e.g. https://portal.example.com. */
  portalUrl: string;
}

const MAX_TITLE_LENGTH = 80;

/** The longest run of backticks in `s`. */
function longestBacktickRun(s: string): number {
  let longest = 0;
  for (const run of s.match(/`+/g) ?? []) {
    longest = Math.max(longest, run.length);
  }
  return longest;
}

/**
 * Inline code that survives backticks in `s`: the delimiter is one backtick
 * longer than any run inside, padded with spaces when needed.
 */
function inlineCode(s: string): string {
  const flat = s.replace(/\s*\n\s*/g, " ");
  const ticks = "`".repeat(longestBacktickRun(flat) + 1);
  const pad = ticks.length > 1 || /^`|`$/.test(flat) ? " " : "";
  return `${ticks}${pad}${flat}${pad}${ticks}`;
}

/** A fenced block whose fence is longer than any backtick run inside. */
function fenced(s: string, info: string): string {
  const fence = "`".repeat(Math.max(3, longestBacktickRun(s) + 1));
  return `${fence}${info}\n${s.replace(/\n+$/, "")}\n${fence}`;
}

const day = (t: string) => new Date(t).toISOString().slice(0, 10);

function shortName(f: HealthFingerprint): string {
  const name = f.exceptionType || f.message.split("\n")[0];
  return name.length > MAX_TITLE_LENGTH
    ? `${name.slice(0, MAX_TITLE_LENGTH - 1)}…`
    : name;
}

/** The URL of the health page of `label`. */
export function targetHealthUrl(
  portalUrl: string,
  label: string,
  source: string,
  windowDays: number,
): string {
  const params = new URLSearchParams({
    source,
    windowDays: String(windowDays),
  });
  return `${portalUrl}/tests/health/${labelPath(label)}?${params}`;
}

/**
 * A Markdown brief for fixing one fingerprint, for a person or an agent to
 * act on without opening the logs.
 */
export function copyAsTask({
  label,
  fingerprint: f,
  runsWith,
  occurrences = f.occurrences,
  source,
  windowDays,
  portalUrl,
}: CopyAsTaskInput): string {
  const lines: string[] = [];
  lines.push(
    label
      ? `# Fix ${shortName(f)} in ${label}`
      : `# Fix shared problem: ${shortName(f)}`,
    "",
  );

  lines.push("## What", "", `- Kind: ${f.kind}`);
  if (f.exceptionType) {
    lines.push(
      `- Type: ${inlineCode(f.exceptionType)}${f.bad ? " (usually a programming bug)" : ""}`,
    );
  }
  lines.push(`- Message: ${inlineCode(f.message)}`);
  if (f.topFrame) lines.push(`- Top frame: ${inlineCode(f.topFrame)}`);
  lines.push("");

  lines.push("## Where", "");
  if (label) {
    lines.push(`- ${inlineCode(label)}`);
  } else {
    lines.push(
      `Seen in ${f.targets} tests, for example:`,
      "",
      ...f.exampleLabels.map((l) => `- ${inlineCode(l)}`),
    );
  }
  lines.push("");

  lines.push(
    "## How often",
    "",
    `In the last ${windowDays} days of the ${inlineCode(source)} build source:`,
    "",
    `- Runs whose log contains it: ${runsWith}`,
    `- Occurrences: ${occurrences}`,
    `- First seen: ${day(f.firstSeen)}`,
    `- Last seen: ${day(f.lastSeen)}`,
    "",
  );

  lines.push("## Excerpt", "", fenced(f.excerpt, "text"), "");

  lines.push("## Example", "");
  if (f.exampleInvocationID) {
    lines.push(
      `- Invocation: ${portalUrl}/bazel-invocations/${f.exampleInvocationID}`,
    );
  } else {
    lines.push("No example invocation is available.");
  }
  if (label) {
    lines.push(
      `- Test health: ${targetHealthUrl(portalUrl, label, source, windowDays)}`,
    );
  }
  lines.push("");

  lines.push(
    "## Done when",
    "",
    label
      ? "The fingerprint no longer appears in this test's logs."
      : "The fingerprint no longer appears in this test's logs, for each of the tests above.",
    "",
  );
  return lines.join("\n");
}
