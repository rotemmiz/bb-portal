import { gql } from "@/graphql/__generated__";

export const GET_TEST_SUMMARY = gql(/* GraphQL */ `
  query GetTestSummary($invocationID: UUID!, $testSummaryID: String!) {
    getTestSummary(invocationID: $invocationID, testSummaryID: $testSummaryID) {
      ...InvocationTestSummaryDetails
    }
    getBazelInvocation(invocationID: $invocationID) {
      id
      startedAt
      bepCompleted
      exitCodeName
      connectionMetadata {
        id
        timeSinceLastConnectionMillis
      }
    }
  }
`);

export const INVOCATION_TEST_SUMMARY_DETAILS_FRAGMENT = gql(/* GraphQL */ `
  fragment InvocationTestSummaryDetails on TestSummary {
    id
    overallStatus
    totalRunCount
    runCount
    attemptCount
    shardCount
    totalNumCached
    firstStartTime
    lastStopTime
    totalRunDurationInMs
    testResults {
      ...InvocationTestResultDetails
    }
    invocationTarget {
      id
      target {
        id
        targetKind
        label
        aspect
        instanceName {
          id
          name
        }
      }
    }
  }
`);

export const INVOCATION_TEST_RESULT_DETAILS_FRAGMENT = gql(/* GraphQL */ `
  fragment InvocationTestResultDetails on TestResult {
    id
    run
    shard
    attempt
    status
    statusDetails
    testAttemptDurationInMs
    testAttemptStart
    cachedLocally
    cachedRemotely
    exitCode
    strategy
    hostname
    timingBreakdown
    testActionOutput {
      ...FileDetails
    }
  }
`);

/** Every run of the target in the history window, newest first. */
export const TEST_TARGET_HISTORY = gql(/* GraphQL */ `
  query TestTargetHistory($targetID: ID!, $invocationID: UUID!) {
    testTargetHistory(targetID: $targetID, invocationID: $invocationID) {
      invocationID
      testSummaryID
      startedAt
      username
      status
      durationMs
      cached
      shardCount
      attemptCount
    }
  }
`);

/** Attempts of the uncached runs of the target over the same window. */
export const TEST_SHARD_HISTORY = gql(/* GraphQL */ `
  query TestShardHistory($targetID: ID!, $invocationID: UUID!) {
    testShardHistory(targetID: $targetID, invocationID: $invocationID) {
      shard
      attempt
      status
      durationMs
    }
  }
`);
