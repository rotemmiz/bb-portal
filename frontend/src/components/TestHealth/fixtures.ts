// Mock API responses for the test health tests. Labels are generic.

import { TestRunOutcome } from "@/graphql/__generated__/graphql";

export const FOO_TEST = "//app/foo:foo_test";
export const BAR_TEST = "//app/bar:bar_test";
export const BAZ_TEST = "//lib/baz:baz_test";

export function dailyPoint(
  day: string,
  {
    runs = 4,
    medianMs = 60_000,
    passed = 2,
    failed = 0,
    flaky = 0,
    crashes = 0,
  } = {},
) {
  return {
    __typename: "DailyPoint" as const,
    day: `${day}T00:00:00Z`,
    runs,
    medianMs,
    passed,
    failed,
    flaky,
    crashes,
    errorLines: 3,
  };
}

export const DAILY = [
  dailyPoint("2026-11-25", { runs: 4, medianMs: 60_000, passed: 2 }),
  dailyPoint("2026-11-26", {
    runs: 5,
    medianMs: 90_000,
    passed: 1,
    flaky: 1,
    failed: 1,
  }),
  dailyPoint("2026-11-27", {
    runs: 3,
    medianMs: 120_000,
    passed: 0,
    failed: 2,
    crashes: 1,
  }),
];

function attempt(
  status: string,
  exitCode: number,
  durationMs: number,
  attemptNumber = 1,
) {
  return {
    __typename: "TestRunAttempt" as const,
    shard: 1,
    run: 1,
    attempt: attemptNumber,
    status,
    exitCode,
    durationMs,
  };
}

function testRun(
  startedAt: string,
  outcome: TestRunOutcome,
  attempts: ReturnType<typeof attempt>[],
  invocationId = "00000000-0000-4000-8000-000000000001",
) {
  const last = attempts[attempts.length - 1];
  return {
    __typename: "TestRun" as const,
    invocationId,
    startedAt,
    durationMs: last?.durationMs ?? 0,
    outcome,
    attempts,
  };
}

/** Most recent first, as returned by the API. */
export const RUNS = [
  testRun(
    "2026-11-27T10:30:00Z",
    TestRunOutcome.TimedOut,
    [attempt("TIMEOUT", 142, 125_000)],
    "00000000-0000-4000-8000-000000000009",
  ),
  testRun("2026-11-27T09:00:00Z", TestRunOutcome.NotRun, []),
  testRun("2026-11-26T09:00:00Z", TestRunOutcome.PassedAfterCrash, [
    attempt("FAILED", 137, 30_000, 1),
    attempt("PASSED", 0, 95_000, 2),
  ]),
  testRun("2026-11-26T08:00:00Z", TestRunOutcome.Passed, [
    attempt("PASSED", 0, 85_000),
  ]),
  testRun("2026-11-25T12:00:00Z", TestRunOutcome.Failed, [
    attempt("FAILED", 1, 61_000),
  ]),
  testRun("2026-11-25T11:00:00Z", TestRunOutcome.Passed, [
    attempt("PASSED", 0, 59_000),
  ]),
];

export function fingerprint(
  id: string,
  overrides: Partial<ReturnType<typeof baseFingerprint>> = {},
) {
  return { ...baseFingerprint(id), ...overrides };
}

function baseFingerprint(id: string) {
  return {
    __typename: "HealthFingerprint" as const,
    id,
    kind: "error",
    exceptionType: null as string | null,
    message: "Failed to get host name",
    topFrame: null as string | null,
    bad: false,
    excerpt: "ERROR Failed to get host name",
    targets: 42,
    runsWith: 300,
    occurrences: 900,
    retryLines: 0,
    firstSeen: "2026-11-14T00:00:00Z",
    lastSeen: "2026-11-27T00:00:00Z",
    exampleInvocationID: "00000000-0000-4000-8000-000000000001" as
      | string
      | null,
    exampleLabels: [FOO_TEST, BAR_TEST],
  };
}

export const SHARED_FINGERPRINT = fingerprint("fp-shared");

export const NPE_FINGERPRINT = fingerprint("fp-npe", {
  kind: "exception",
  exceptionType: "java.lang.NullPointerException",
  message: 'Cannot invoke "Foo.bar()" because "foo" is null',
  topFrame: "com.example.Foo.run(Foo.java:42)",
  bad: true,
  excerpt:
    "java.lang.NullPointerException\n  at com.example.Foo.run(Foo.java:42)",
  targets: 1,
  runsWith: 12,
  occurrences: 48,
  exampleLabels: [FOO_TEST],
});

function slowTest(label: string, totalMs: number) {
  return {
    __typename: "SlowTest" as const,
    label,
    runs: 12,
    totalMs,
    medianMs: 90_000,
    earlierMedianMs: 60_000,
    recentMedianMs: 120_000,
    daily: DAILY,
  };
}

export function testHealthResponse({
  source = "main",
  sources = ["main", "branch"],
  logScanning = true,
  labelPrefix = "",
}: {
  source?: string | null;
  sources?: string[];
  logScanning?: boolean;
  labelPrefix?: string;
} = {}) {
  const foo = labelPrefix ? `${labelPrefix}:foo_test` : FOO_TEST;
  return {
    testHealth: {
      __typename: "TestHealth" as const,
      sources,
      source,
      logScanning,
      windowStart: "2026-11-14T00:00:00Z",
      totals: {
        __typename: "TestHealthTotals" as const,
        testTimeMs: 3_600_000,
        labels: 3,
        flakyLabels: 1,
        crashingLabels: 1,
        sharedProblems: logScanning ? 1 : 0,
        labelsWithBadExceptions: logScanning ? 1 : 0,
      },
      sharedProblems: logScanning ? [SHARED_FINGERPRINT] : [],
      slowest: [slowTest(foo, 1_080_000), slowTest(BAR_TEST, 540_000)],
      slowedDown: [slowTest(foo, 1_080_000)],
      flaky: [
        {
          __typename: "FlakyTest" as const,
          label: BAR_TEST,
          runs: 12,
          flakyDays: 2,
          flakyRuns: 3,
          failed: 1,
          daily: DAILY,
        },
      ],
      crashing: [
        {
          __typename: "CrashingTest" as const,
          label: BAZ_TEST,
          runs: 12,
          crashes: 2,
          timeouts: 1,
          daily: DAILY,
        },
      ],
      testSpecificErrors: logScanning
        ? [
            {
              __typename: "TargetFingerprint" as const,
              label: foo,
              runsWith: 12,
              occurrences: 48,
              shared: false,
              fingerprint: NPE_FINGERPRINT,
            },
          ]
        : [],
    },
  };
}

export function targetHealthResponse({
  latest = true,
  logScanning = true,
  runsTruncated = false,
  cachedRuns = 0,
} = {}) {
  return {
    targetHealth: {
      __typename: "TargetHealth" as const,
      label: FOO_TEST,
      source: "main",
      logScanning,
      daily: DAILY,
      runs: RUNS,
      runsTruncated,
      cachedRuns,
      fingerprints: logScanning
        ? [
            {
              __typename: "TargetFingerprint" as const,
              label: FOO_TEST,
              runsWith: 12,
              occurrences: 48,
              shared: false,
              fingerprint: NPE_FINGERPRINT,
            },
            {
              __typename: "TargetFingerprint" as const,
              label: FOO_TEST,
              runsWith: 10,
              occurrences: 20,
              shared: true,
              fingerprint: SHARED_FINGERPRINT,
            },
          ]
        : [],
      slow: {
        __typename: "SlowTest" as const,
        label: FOO_TEST,
        runs: 12,
        totalMs: 1_080_000,
        medianMs: 90_000,
        earlierMedianMs: 60_000,
        recentMedianMs: 120_000,
      },
      flaky: {
        __typename: "FlakyTest" as const,
        label: FOO_TEST,
        runs: 12,
        flakyDays: 1,
        flakyRuns: 1,
        failed: 0,
      },
      crashing: {
        __typename: "CrashingTest" as const,
        label: FOO_TEST,
        runs: 12,
        crashes: 1,
        timeouts: 0,
      },
    },
    findTestSummaries: {
      __typename: "TestSummaryConnection" as const,
      edges: latest
        ? [
            {
              __typename: "TestSummaryEdge" as const,
              node: {
                __typename: "TestSummary" as const,
                id: "test-summary-7",
                invocationTarget: {
                  __typename: "InvocationTarget" as const,
                  id: "invocation-target-7",
                  target: { __typename: "Target" as const, id: "target-7" },
                  bazelInvocation: {
                    __typename: "BazelInvocation" as const,
                    id: "invocation-7",
                    invocationID: "00000000-0000-4000-8000-000000000007",
                  },
                },
              },
            },
          ]
        : [],
    },
  };
}
