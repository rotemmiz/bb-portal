import {
  ApolloClient,
  ApolloLink,
  InMemoryCache,
  Observable,
} from "@apollo/client";
import { ApolloProvider } from "@apollo/client/react";
import { parse } from "graphql";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { POLL_INTERVAL_MS } from "./constants";
import { useLiveQuery } from "./useLiveQuery";

// Parsed from a plain string so GraphQL codegen, which validates every
// gql-tagged document against the real schema, does not pick it up.
const QUERY = parse(`
  query Live($id: ID!) {
    thing(id: $id) {
      id
      state
    }
  }
`);
type Data = {
  thing: { __typename: "Thing"; id: string; state: string } | null;
};
type Vars = { id: string };

const requests: Vars[] = [];
let states: string[] = [];
/** 1-based request numbers that should fail with a network error. */
let failing = new Set<number>();
/** 1-based request numbers that return a null field next to an error. */
let partial = new Set<number>();
let root: Root;
let result: ReturnType<typeof useLiveQuery<Data, Vars>>;

function Probe({
  id,
  fetchPolicy,
  errorPolicy,
}: {
  id: string;
  fetchPolicy?: "network-only" | "no-cache";
  errorPolicy?: "none" | "all";
}) {
  // Inline arrow on purpose: its identity changes on every render.
  result = useLiveQuery<Data, Vars>(
    QUERY as never,
    { id },
    (data) => data?.thing?.state === "RUNNING",
    { fetchPolicy, errorPolicy },
  );
  return null;
}

function render(client: ApolloClient, ui: ReactNode) {
  return act(async () => {
    root.render(<ApolloProvider client={client}>{ui}</ApolloProvider>);
  });
}

function advance(ms: number) {
  return act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
}

function makeClient() {
  return new ApolloClient({
    cache: new InMemoryCache(),
    link: new ApolloLink((operation) => {
      requests.push(operation.variables as Vars);
      const state = states[Math.min(requests.length - 1, states.length - 1)];
      if (failing.has(requests.length)) {
        return new Observable((observer) => {
          observer.error(new Error("poll failed"));
        });
      }
      if (partial.has(requests.length)) {
        return new Observable((observer) => {
          observer.next({
            data: { thing: null },
            errors: [{ message: "transient database error" }],
          });
          observer.complete();
        });
      }
      return new Observable((observer) => {
        observer.next({
          data: {
            thing: { __typename: "Thing", id: operation.variables.id, state },
          },
        });
        observer.complete();
      });
    }),
  });
}

beforeEach(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  vi.useFakeTimers();
  requests.length = 0;
  failing = new Set();
  partial = new Set();
  root = createRoot(document.createElement("div"));
});

afterEach(async () => {
  await act(async () => root.unmount());
  vi.useRealTimers();
});

test("polls while live and stops after a non-live response", async () => {
  states = ["RUNNING", "RUNNING", "DONE"];
  await render(makeClient(), <Probe id="a" />);
  await advance(20);
  expect(requests).toHaveLength(1);
  expect(result.live).toBe(true);
  expect(result.loading).toBe(false);

  await advance(POLL_INTERVAL_MS);
  expect(requests).toHaveLength(2);
  expect(result.data?.thing?.state).toBe("RUNNING");

  await advance(POLL_INTERVAL_MS);
  expect(requests).toHaveLength(3);
  expect(result.data?.thing?.state).toBe("DONE");
  expect(result.live).toBe(false);

  await advance(POLL_INTERVAL_MS * 2);
  expect(requests).toHaveLength(3);
});

test("does not poll when the first response is not live", async () => {
  states = ["DONE"];
  await render(makeClient(), <Probe id="a" />);
  await advance(POLL_INTERVAL_MS * 2);
  expect(requests).toHaveLength(1);
  expect(result.live).toBe(false);
});

test("restarts polling when variables switch to a running item", async () => {
  states = ["DONE", "RUNNING", "RUNNING", "RUNNING"];
  const client = makeClient();
  await render(client, <Probe id="a" />);
  await advance(POLL_INTERVAL_MS * 2);
  expect(requests).toHaveLength(1);

  await render(client, <Probe id="b" />);
  await advance(20);
  expect(requests).toHaveLength(2);
  expect(result.live).toBe(true);
  await advance(POLL_INTERVAL_MS);
  expect(requests).toHaveLength(3);
  expect(requests.at(-1)).toEqual({ id: "b" });
});

test("loading is only true for the initial load", async () => {
  states = ["RUNNING"];
  const seen: boolean[] = [];
  function Spy() {
    const r = useLiveQuery<Data, Vars>(QUERY as never, { id: "a" }, () => true);
    seen.push(r.loading);
    return null;
  }
  await render(makeClient(), <Spy />);
  await advance(POLL_INTERVAL_MS * 3);
  expect(seen[0]).toBe(true);
  expect(seen.slice(1).every((l) => !l)).toBe(true);
});

test.each([
  "none",
  "all",
] as const)("keeps last good data and keeps polling after a failed poll (errorPolicy %s)", async (errorPolicy) => {
  states = ["RUNNING", "RUNNING", "DONE"];
  failing = new Set([2]);
  await render(makeClient(), <Probe id="a" errorPolicy={errorPolicy} />);
  await advance(20);
  const first = result.data;
  expect(first?.thing?.state).toBe("RUNNING");

  await advance(POLL_INTERVAL_MS);
  expect(requests).toHaveLength(2);
  expect(result.error).toBeDefined();
  expect(result.data).toBe(first);
  expect(result.live).toBe(true);

  await advance(POLL_INTERVAL_MS);
  expect(requests).toHaveLength(3);
  expect(result.error).toBeUndefined();
  expect(result.data?.thing?.state).toBe("DONE");
  expect(result.live).toBe(false);
});

test("keeps the same data object when the payload is unchanged", async () => {
  states = ["RUNNING"];
  await render(makeClient(), <Probe id="a" />);
  await advance(20);
  const first = result.data;
  await advance(POLL_INTERVAL_MS * 2);
  expect(requests.length).toBeGreaterThan(2);
  expect(result.data).toBe(first);
});

test("keeps the same data object without the cache too", async () => {
  states = ["RUNNING"];
  await render(makeClient(), <Probe id="a" fetchPolicy="no-cache" />);
  await advance(20);
  const first = result.data;
  expect(first?.thing?.state).toBe("RUNNING");
  await advance(POLL_INTERVAL_MS * 2);
  expect(requests.length).toBeGreaterThan(2);
  expect(result.data).toBe(first);
});

test("a partial response with errors does not end live updates", async () => {
  states = ["RUNNING", "RUNNING", "RUNNING", "DONE"];
  partial = new Set([2]);
  await render(makeClient(), <Probe id="a" errorPolicy="all" />);
  await advance(20);
  expect(result.live).toBe(true);

  // The nulled field reads as not live, but it came with an error.
  await advance(POLL_INTERVAL_MS);
  expect(requests).toHaveLength(2);
  expect(result.error).toBeDefined();
  expect(result.live).toBe(true);

  await advance(POLL_INTERVAL_MS);
  expect(requests).toHaveLength(3);
  expect(result.error).toBeUndefined();
  expect(result.live).toBe(true);

  await advance(POLL_INTERVAL_MS);
  expect(requests).toHaveLength(4);
  expect(result.live).toBe(false);
  await advance(POLL_INTERVAL_MS * 2);
  expect(requests).toHaveLength(4);
});
