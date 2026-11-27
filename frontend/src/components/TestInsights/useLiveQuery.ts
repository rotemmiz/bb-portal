import type { TypedDocumentNode } from "@apollo/client";
import { useQuery } from "@apollo/client/react";
import { useEffect, useRef } from "react";
import { POLL_INTERVAL_MS } from "./constants";

type QueryResult = ReturnType<typeof useQuery>;
type QueryError = QueryResult["error"];

/**
 * Runs a query and refetches it every POLL_INTERVAL_MS while `isLive` returns
 * true for the latest response. Polling stops once a response without errors
 * is no longer live and restarts if it becomes live again (e.g. variables
 * change).
 *
 * Pass `fetchPolicy: "no-cache"` for large results: normalising tens of
 * thousands of rows into the Apollo cache costs seconds of main-thread time.
 *
 * Pass `errorPolicy: "all"` to receive partial data next to GraphQL errors,
 * e.g. to tell a missing item (a null field plus a not-found error) apart
 * from a failed request.
 */
export function useLiveQuery<TData, TVars extends Record<string, unknown>>(
  query: TypedDocumentNode<TData, TVars>,
  variables: TVars,
  isLive: (data: TData | undefined) => boolean,
  options: {
    fetchPolicy?: "network-only" | "no-cache";
    errorPolicy?: "none" | "all";
  } = {},
): {
  data: TData | undefined;
  loading: boolean;
  error?: QueryError;
  live: boolean;
  refetch: () => Promise<unknown>;
} {
  const fetchPolicy = options.fetchPolicy ?? "network-only";
  const { data, loading, error, startPolling, stopPolling, refetch } = useQuery(
    query,
    {
      variables,
      fetchPolicy,
      nextFetchPolicy: fetchPolicy,
      errorPolicy: options.errorPolicy ?? "none",
      notifyOnNetworkStatusChange: false,
    },
  );

  // With errorPolicy "none" Apollo 4 keeps the last good `data` when a poll
  // fails (`error` is set and polling continues). With "all" a failed request
  // blanks `data`, so keep the last good response for the same variables
  // ourselves: a transient error neither blanks the view nor ends live
  // updates. Pinned by tests for both error policies.
  const varsKey = JSON.stringify(variables);
  const lastGood = useRef<{ key: string; data: TData } | undefined>(undefined);
  if (data !== undefined) {
    lastGood.current = { key: varsKey, data: data as TData };
  }
  const shown =
    data === undefined && error && lastGood.current?.key === varsKey
      ? lastGood.current.data
      : (data as TData | undefined);

  // Reduce to a boolean so an unstable `isLive` identity cannot retrigger the
  // effect. A response with errors keeps the previous value: with "all" it
  // may carry partial data (e.g. a field nulled by a transient database
  // error) that would otherwise read as finished and stop polling for good.
  const lastLive = useRef<{ key: string; live: boolean } | undefined>(
    undefined,
  );
  const live =
    error && lastLive.current?.key === varsKey
      ? lastLive.current.live
      : isLive(shown);
  lastLive.current = { key: varsKey, live };

  useEffect(() => {
    if (!live) return;
    startPolling(POLL_INTERVAL_MS);
    return stopPolling;
  }, [live, startPolling, stopPolling]);

  return {
    data: shown,
    loading,
    error,
    live,
    refetch,
  };
}
