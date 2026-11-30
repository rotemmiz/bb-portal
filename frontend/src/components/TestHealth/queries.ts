import {
  type FragmentType,
  getFragmentData,
  gql,
} from "@/graphql/__generated__";
import type {
  GetTargetHealthQuery,
  GetTestHealthQuery,
  HealthDailyPointFragment,
  HealthFingerprintFieldsFragment,
} from "@/graphql/__generated__/graphql";

export const HEALTH_DAILY_POINT = gql(/* GraphQL */ `
  fragment HealthDailyPoint on DailyPoint {
    day
    runs
    medianMs
    passed
    failed
    flaky
    crashes
    errorLines
  }
`);

export const HEALTH_FINGERPRINT_FIELDS = gql(/* GraphQL */ `
  fragment HealthFingerprintFields on HealthFingerprint {
    id
    kind
    exceptionType
    message
    topFrame
    bad
    excerpt
    targets
    runsWith
    occurrences
    retryLines
    firstSeen
    lastSeen
    exampleInvocationID
    exampleLabels
  }
`);

export const TEST_HEALTH = gql(/* GraphQL */ `
  query GetTestHealth(
    $source: String
    $windowDays: Int
    $pathPrefix: String
    $limit: Int
  ) {
    testHealth(
      source: $source
      windowDays: $windowDays
      pathPrefix: $pathPrefix
      limit: $limit
    ) {
      sources
      source
      logScanning
      windowStart
      totals {
        testTimeMs
        labels
        flakyLabels
        crashingLabels
        sharedProblems
        labelsWithBadExceptions
      }
      sharedProblems {
        ...HealthFingerprintFields
      }
      slowest {
        label
        runs
        totalMs
        medianMs
        earlierMedianMs
        recentMedianMs
        daily {
          ...HealthDailyPoint
        }
      }
      slowedDown {
        label
        runs
        totalMs
        medianMs
        earlierMedianMs
        recentMedianMs
        daily {
          ...HealthDailyPoint
        }
      }
      flaky {
        label
        runs
        flakyDays
        flakyRuns
        failed
        daily {
          ...HealthDailyPoint
        }
      }
      crashing {
        label
        runs
        crashes
        timeouts
        daily {
          ...HealthDailyPoint
        }
      }
      testSpecificErrors {
        label
        runsWith
        occurrences
        shared
        fingerprint {
          ...HealthFingerprintFields
        }
      }
    }
  }
`);

/**
 * The health of one label, plus its latest test summary still kept, which
 * links to the per-invocation test page.
 */
export const TARGET_HEALTH = gql(/* GraphQL */ `
  query GetTargetHealth($label: String!, $source: String, $windowDays: Int) {
    targetHealth(label: $label, source: $source, windowDays: $windowDays) {
      label
      source
      logScanning
      daily {
        ...HealthDailyPoint
      }
      runs {
        invocationId
        startedAt
        durationMs
        outcome
        attempts {
          shard
          run
          attempt
          status
          exitCode
          durationMs
        }
      }
      runsTruncated
      cachedRuns
      fingerprints {
        label
        runsWith
        occurrences
        shared
        fingerprint {
          ...HealthFingerprintFields
        }
      }
      slow {
        label
        runs
        totalMs
        medianMs
        earlierMedianMs
        recentMedianMs
      }
      flaky {
        label
        runs
        flakyDays
        flakyRuns
        failed
      }
      crashing {
        label
        runs
        crashes
        timeouts
      }
    }
    findTestSummaries(
      first: 1
      orderBy: { field: FIRST_START_TIME, direction: DESC }
      where: { hasInvocationTargetWith: [{ hasTargetWith: [{ label: $label }] }] }
    ) {
      edges {
        node {
          id
          invocationTarget {
            id
            target {
              id
            }
            bazelInvocation {
              id
              invocationID
            }
          }
        }
      }
    }
  }
`);

export type HealthFingerprint = Omit<
  HealthFingerprintFieldsFragment,
  " $fragmentName" | "__typename"
>;
export type DailyPoint = Omit<
  HealthDailyPointFragment,
  " $fragmentName" | "__typename"
>;

type WithDaily<T> = Omit<T, "daily"> & { daily: DailyPoint[] };
type WithFingerprint<T> = Omit<T, "fingerprint"> & {
  fingerprint: HealthFingerprint;
};

type RawTestHealth = GetTestHealthQuery["testHealth"];
export type SlowTest = WithDaily<RawTestHealth["slowest"][number]>;
export type FlakyTest = WithDaily<RawTestHealth["flaky"][number]>;
export type CrashingTest = WithDaily<RawTestHealth["crashing"][number]>;
export type TargetFingerprint = WithFingerprint<
  RawTestHealth["testSpecificErrors"][number]
>;

export type TestHealthData = Omit<
  RawTestHealth,
  | "sharedProblems"
  | "slowest"
  | "slowedDown"
  | "flaky"
  | "crashing"
  | "testSpecificErrors"
> & {
  sharedProblems: HealthFingerprint[];
  slowest: SlowTest[];
  slowedDown: SlowTest[];
  flaky: FlakyTest[];
  crashing: CrashingTest[];
  testSpecificErrors: TargetFingerprint[];
};

type RawTargetHealth = NonNullable<GetTargetHealthQuery["targetHealth"]>;
export type TestRun = RawTargetHealth["runs"][number];
export type TargetHealthData = Omit<
  RawTargetHealth,
  "daily" | "fingerprints"
> & {
  daily: DailyPoint[];
  fingerprints: TargetFingerprint[];
};

type MaskedDaily = FragmentType<typeof HEALTH_DAILY_POINT>;
type MaskedFingerprint = FragmentType<typeof HEALTH_FINGERPRINT_FIELDS>;

const daily = <T extends { daily: MaskedDaily[] }>(t: T): WithDaily<T> => ({
  ...t,
  daily: unmaskDaily(t.daily),
});

function unmaskDaily(points: MaskedDaily[]): DailyPoint[] {
  return points.map((p) => getFragmentData(HEALTH_DAILY_POINT, p));
}

const fingerprint = <T extends { fingerprint: MaskedFingerprint }>(
  t: T,
): WithFingerprint<T> => ({
  ...t,
  fingerprint: getFragmentData(HEALTH_FINGERPRINT_FIELDS, t.fingerprint),
});

/** The test health response with its fragments read. */
export function unmaskTestHealth(h: RawTestHealth): TestHealthData {
  return {
    ...h,
    sharedProblems: h.sharedProblems.map((f) =>
      getFragmentData(HEALTH_FINGERPRINT_FIELDS, f),
    ),
    slowest: h.slowest.map(daily),
    slowedDown: h.slowedDown.map(daily),
    flaky: h.flaky.map(daily),
    crashing: h.crashing.map(daily),
    testSpecificErrors: h.testSpecificErrors.map(fingerprint),
  };
}

/** The target health response with its fragments read. */
export function unmaskTargetHealth(h: RawTargetHealth): TargetHealthData {
  return {
    ...h,
    daily: unmaskDaily(h.daily),
    fingerprints: h.fingerprints.map(fingerprint),
  };
}
