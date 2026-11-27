import {
  ApolloClient,
  ApolloLink,
  InMemoryCache,
  Observable,
} from "@apollo/client";
import { ApolloProvider } from "@apollo/client/react";
import type { MockLink } from "@apollo/client/testing";
import { MockedProvider } from "@apollo/client/testing/react";
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from "@tanstack/react-router";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import {
  afterAll,
  afterEach,
  beforeAll,
  beforeEach,
  expect,
  test,
  vi,
} from "vitest";
import { isTestSummaryLive } from "@/components/pages/TestSummary";
import { POLL_INTERVAL_MS } from "@/components/TestInsights/constants";
import {
  BASELINE_REFETCH_MS,
  INVOCATION_TEST_BASELINES,
  INVOCATION_TEST_OVERVIEW,
  isOverviewLive,
  TestDashboard,
} from ".";

vi.mock("@/components/charts/EChart", () => ({ EChart: () => null }));

const INVOCATION_ID = "00000000-0000-4000-8000-000000000001";

function row(
  id: string,
  label: string,
  status: string,
  durationMs: number | null,
) {
  return {
    __typename: "InvocationTestRow",
    testSummaryID: id,
    targetID: `target-${id}`,
    label,
    status,
    durationMs,
    cached: false,
    shardCount: 1,
    attemptCount: status === "FLAKY" ? 2 : 1,
    firstStartTime: "2026-01-01T00:00:10Z",
    lastStopTime: status ? "2026-01-01T00:01:40Z" : null,
    queueMs: 1200,
  };
}

function overview(
  tests: ReturnType<typeof row>[],
  complete = false,
  // Time since the build tool last talked to the server; over a minute
  // without completing means the invocation was abandoned.
  sinceConnectionMs = 1000,
) {
  return {
    getBazelInvocation: {
      __typename: "BazelInvocation",
      id: "invocation-1",
      bepCompleted: complete,
      exitCodeName: complete ? "SUCCESS" : null,
      connectionMetadata: {
        __typename: "ConnectionMetadata",
        id: "connection-1",
        timeSinceLastConnectionMillis: sinceConnectionMs,
      },
    },
    invocationTestOverview: {
      __typename: "InvocationTestOverview",
      invocationID: INVOCATION_ID,
      startedAt: "2026-01-01T00:00:00Z",
      endedAt: complete ? "2026-01-01T00:05:00Z" : null,
      complete,
      tests,
    },
  };
}

// Median 30 s. Left out one at a time, each 10 s run is faster than the
// others' 50 s median and each 50 s run slower than their 10 s median, so
// half of a single run's flags in either direction are expected noise.
const NOISY_RUNS = [10000, 10000, 10000, 50000, 50000, 50000];

function mocks(
  tests: ReturnType<typeof row>[],
  { complete = false, baselinesFail = false, sinceConnectionMs = 1000 } = {},
): MockLink.MockedResponse[] {
  return [
    {
      request: {
        query: INVOCATION_TEST_OVERVIEW,
        variables: { invocationID: INVOCATION_ID },
      },
      result: { data: overview(tests, complete, sinceConnectionMs) },
      maxUsageCount: Number.POSITIVE_INFINITY,
    },
    {
      request: {
        query: INVOCATION_TEST_BASELINES,
        variables: { invocationID: INVOCATION_ID },
      },
      ...(baselinesFail && { error: new Error("baselines timed out") }),
      result: {
        data: {
          invocationTestBaselines: ["ts-slow", "ts-flaky"].map((id) => ({
            __typename: "TestBaseline",
            testSummaryID: id,
            medianMs: 30000,
            runCount: NOISY_RUNS.length,
            recent: NOISY_RUNS.map((durationMs) => ({
              __typename: "BaselineRun",
              durationMs,
              status: "PASSED",
            })),
          })),
        },
      },
      maxUsageCount: Number.POSITIVE_INFINITY,
    },
  ];
}

let root: Root;
let container: HTMLDivElement;

// Browser APIs antd relies on that jsdom does not provide.
beforeAll(() => {
  vi.stubGlobal(
    "ResizeObserver",
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  );
  vi.stubGlobal("matchMedia", (query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addListener() {},
    removeListener() {},
    addEventListener() {},
    removeEventListener() {},
    dispatchEvent: () => false,
  }));
  const getComputedStyle = window.getComputedStyle.bind(window);
  vi.stubGlobal("getComputedStyle", (el: Element) => getComputedStyle(el));
});

afterAll(() => {
  vi.unstubAllGlobals();
});

beforeEach(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  container = document.createElement("div");
  document.body.appendChild(container);
  root = createRoot(container);
});

afterEach(() => {
  act(() => root.unmount());
  container.remove();
  vi.useRealTimers();
});

/** Renders `ui` as the root route of a real (memory) router. */
function withRouter(ui: ReactNode) {
  const router = createRouter({
    routeTree: createRootRoute({ component: () => ui }),
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });
  return <RouterProvider router={router as never} />;
}

async function render(ui: ReactNode, responses: MockLink.MockedResponse[]) {
  await act(async () => {
    root.render(
      <MockedProvider mocks={responses}>{withRouter(ui)}</MockedProvider>,
    );
  });
}

/** MockLink answers after a short realistic delay; wait for the UI. */
async function waitFor(check: () => boolean, timeoutMs = 2000) {
  const end = Date.now() + timeoutMs;
  while (!check() && Date.now() < end) {
    await act(async () => {
      await new Promise((r) => setTimeout(r, 10));
    });
  }
}

function subtitle(title: string): string {
  const found = [...container.querySelectorAll("[data-kpi]")].find(
    (t) => t.getAttribute("data-kpi") === title,
  );
  return found?.querySelector("[data-kpi-subtitle]")?.textContent ?? "";
}

function tile(title: string): string {
  const tiles = [...container.querySelectorAll("[data-kpi]")];
  const found = tiles.find((t) => t.getAttribute("data-kpi") === title);
  return found?.querySelector("[data-kpi-value]")?.textContent ?? "";
}

test("summarises a running invocation against its baselines", async () => {
  await render(
    <TestDashboard invocationId={INVOCATION_ID} />,
    mocks([
      row("ts-slow", "//pkg:slow_test", "PASSED", 90000),
      row("ts-flaky", "//pkg:flaky_test", "FLAKY", 4000),
      row("ts-running", "//pkg:running_test", "", null),
    ]),
  );

  await waitFor(() => tile("Unusually slow") !== "");
  const text = container.textContent ?? "";
  expect(text).toContain("2 / 3 done");
  expect(text).toContain("1 running");
  expect(tile("Unusually slow")).toBe("1");
  expect(tile("Unusually fast")).toBe("1");
  // ts-slow and ts-flaky are compared: 0.5 + 0.5 expected each way.
  expect(subtitle("Unusually slow")).toBe("≈1 expected from normal variation");
  expect(subtitle("Unusually fast")).toBe("≈1 expected from normal variation");
  expect(tile("Flaky")).toBe("1");

  expect(container.textContent).toContain("Unusual this run");
  const changes = container.querySelector("[data-biggest-changes]");
  expect(changes?.textContent).toContain("Slower than usual (1)");
  expect(changes?.textContent).toContain("Faster than usual (1)");
  expect(changes?.textContent).toContain("Flaky / failed (1)");
  expect(changes?.textContent).toContain("//pkg:slow_test");
  expect(changes?.textContent).toContain("3.0×");
  const link = changes?.querySelector("a");
  expect(link?.textContent).toBe("//pkg:slow_test");
  expect(link?.getAttribute("href")).toBe(
    `/bazel-invocations/${INVOCATION_ID}/tests/ts-slow`,
  );
});

test("passes the baselines to the table below", async () => {
  const table = vi.fn((_b: Map<string, unknown> | undefined) => null);
  await render(
    <TestDashboard invocationId={INVOCATION_ID}>{table}</TestDashboard>,
    mocks([row("ts-slow", "//pkg:slow_test", "PASSED", 90000)]),
  );
  await waitFor(() => table.mock.calls.at(-1)?.[0] !== undefined);
  const last = table.mock.calls.at(-1)?.[0];
  expect(last?.get("ts-slow")).toMatchObject({
    medianMs: 30000,
    runCount: NOISY_RUNS.length,
  });
});

test("shows an empty state for a finished invocation without tests", async () => {
  const table = vi.fn(() => null);
  await render(
    <TestDashboard invocationId={INVOCATION_ID}>{table}</TestDashboard>,
    mocks([], { complete: true }),
  );
  await waitFor(() => !!container.textContent?.includes("No tests"));
  expect(container.textContent).toContain("No tests in this invocation");
  expect(container.textContent).not.toContain("Live");
});

test("waits for tests of a running invocation and keeps the table", async () => {
  const table = vi.fn(() => <div data-table />);
  await render(
    <TestDashboard invocationId={INVOCATION_ID}>{table}</TestDashboard>,
    mocks([]),
  );
  await waitFor(() => !!container.textContent?.includes("No tests"));
  expect(container.textContent).toContain("No tests yet");
  expect(container.textContent).toContain("Live");
  expect(container.textContent).not.toContain("No tests in this invocation");
  expect(container.querySelector("[data-table]")).not.toBeNull();
});

test("shows baselines as unavailable when they fail to load", async () => {
  await render(
    <TestDashboard invocationId={INVOCATION_ID} />,
    mocks([row("ts-slow", "//pkg:slow_test", "PASSED", 90000)], {
      complete: true,
      baselinesFail: true,
    }),
  );
  await waitFor(() => tile("Unusually slow") !== "");
  expect(tile("Unusually slow")).toBe("—");
  expect(tile("Test time vs usual")).toBe("—");
  expect(tile("Done")).toBe("100%");
  expect(container.querySelector("[data-kpi] .ant-skeleton")).toBeNull();
  expect(container.querySelector(".ant-skeleton")).toBeNull();
  expect(container.textContent).toContain(
    "Comparison with earlier runs is unavailable",
  );
  expect(container.textContent).toContain("Baselines unavailable");
});

/**
 * Renders the dashboard against a scripted server. `overviewTests(n)` gives
 * the tests of the n-th overview response; `baselinesFail(n)` whether the
 * n-th baselines request fails.
 */
async function renderScripted(
  overviewTests: (n: number) => ReturnType<typeof row>[],
  baselinesFail: (n: number) => boolean = () => false,
  sinceConnectionMs: (n: number) => number = () => 1000,
  onTableRefresh?: () => void,
) {
  vi.useFakeTimers();
  const counts = { overview: 0, baselines: 0 };
  const client = new ApolloClient({
    cache: new InMemoryCache(),
    link: new ApolloLink((operation) => {
      const isOverview = operation.operationName === "InvocationTestOverview";
      const n = isOverview ? ++counts.overview : ++counts.baselines;
      return new Observable((observer) => {
        if (!isOverview && baselinesFail(n)) {
          observer.error(new Error("baselines timed out"));
          return;
        }
        observer.next({
          data: isOverview
            ? overview(overviewTests(n), false, sinceConnectionMs(n))
            : { invocationTestBaselines: [] },
        });
        observer.complete();
      });
    }),
  });
  await act(async () => {
    root.render(
      <ApolloProvider client={client}>
        {withRouter(
          <TestDashboard
            invocationId={INVOCATION_ID}
            onTableRefresh={onTableRefresh}
          />,
        )}
      </ApolloProvider>,
    );
  });
  await advance(0);
  return counts;
}

const advance = (ms: number) =>
  act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });

const testA = row("ts-a", "//pkg:a_test", "", null);
const testB = row("ts-b", "//pkg:b_test", "", null);

test("refetches baselines when tests appear, at most every 30 s", async () => {
  // One test on the first response, two from the second poll on.
  const counts = await renderScripted((n) =>
    n === 1 ? [testA] : [testA, testB],
  );
  expect(counts.baselines).toBe(1);

  // The poll at 5 s reports a new test: refetch, but not before 30 s.
  await advance(POLL_INTERVAL_MS + 1000);
  expect(counts.overview).toBe(2);
  expect(counts.baselines).toBe(1);
  await advance(BASELINE_REFETCH_MS - POLL_INTERVAL_MS - 2000);
  expect(counts.baselines).toBe(1);
  await advance(1000);
  expect(counts.baselines).toBe(2);

  // No new tests since: polling continues without baseline refetches.
  await advance(2 * BASELINE_REFETCH_MS);
  expect(counts.overview).toBeGreaterThan(10);
  expect(counts.baselines).toBe(2);
});

test("fetches baselines for the first tests of an invocation that started empty", async () => {
  const counts = await renderScripted((n) => (n === 1 ? [] : [testA, testB]));
  expect(counts.baselines).toBe(1);
  await advance(BASELINE_REFETCH_MS);
  expect(counts.overview).toBeGreaterThan(1);
  expect(counts.baselines).toBe(2);
});

test("retries failed baselines while the invocation runs", async () => {
  const counts = await renderScripted(
    () => [testA],
    (n) => n <= 2,
  );
  expect(counts.baselines).toBe(1);
  expect(tile("Unusually slow")).toBe("—");

  await advance(BASELINE_REFETCH_MS);
  expect(counts.baselines).toBe(2);
  expect(tile("Unusually slow")).toBe("—");

  await advance(BASELINE_REFETCH_MS);
  expect(counts.baselines).toBe(3);
  expect(tile("Unusually slow")).toBe("0");
  expect(container.textContent).not.toContain("unavailable");
});

test("an abandoned invocation is not live and is not polled", async () => {
  const counts = await renderScripted(
    () => [testA, row("ts-done", "//pkg:done_test", "PASSED", 1000)],
    () => false,
    () => 61_000,
  );
  expect(counts.overview).toBe(1);
  const text = container.textContent ?? "";
  expect(text).not.toContain("Live");
  expect(text).not.toContain("1 running");
  expect(text).toContain("1 no result");

  await advance(POLL_INTERVAL_MS * 3);
  expect(counts.overview).toBe(1);
});

test("stops polling once the build tool goes away", async () => {
  const counts = await renderScripted(
    () => [testA],
    () => false,
    (n) => (n === 1 ? 1000 : 61_000),
  );
  expect(container.textContent).toContain("1 running");
  await advance(POLL_INTERVAL_MS);
  expect(counts.overview).toBe(2);
  expect(container.textContent).toContain("1 no result");
  await advance(POLL_INTERVAL_MS * 3);
  expect(counts.overview).toBe(2);
});

test.each([
  ["running", false, 1000, true],
  ["completed", true, 1000, false],
  ["abandoned", false, 61_000, false],
] as const)("the dashboard and the test page agree on a %s invocation", (_name, complete, sinceConnectionMs, live) => {
  const data = overview([testA], complete, sinceConnectionMs);
  expect(isOverviewLive(data as never)).toBe(live);
  expect(
    isTestSummaryLive({
      getBazelInvocation: data.getBazelInvocation,
      getTestSummary: { id: "ts-a" },
    } as never),
  ).toBe(live);
});

test("refreshes the table as tests change, throttled, and once at the end", async () => {
  const refresh = vi.fn();
  const done = (id: string) => row(id, `//pkg:${id}`, "PASSED", 1000);
  // New results on polls 2 and 3, nothing new on poll 4 and 5, then the
  // build tool goes away on poll 6.
  const tests = (n: number) =>
    n === 1 ? [testA] : n === 2 ? [done("ts-a")] : [done("ts-a"), testB];
  const counts = await renderScripted(
    tests,
    () => false,
    (n) => (n >= 6 ? 61_000 : 1000),
    refresh,
  );
  expect(counts.overview).toBe(1);
  await advance(POLL_INTERVAL_MS); // poll 2: changed
  expect(refresh).not.toHaveBeenCalled();
  await advance(POLL_INTERVAL_MS); // poll 3 at 10 s: changed
  expect(refresh).toHaveBeenCalledTimes(1);
  await advance(POLL_INTERVAL_MS); // poll 4: unchanged; poll 3 still pending
  await advance(POLL_INTERVAL_MS); // poll 5 at 20 s
  expect(refresh).toHaveBeenCalledTimes(2);
  await advance(POLL_INTERVAL_MS); // poll 6: no longer live
  expect(counts.overview).toBe(6);
  expect(refresh).toHaveBeenCalledTimes(3);
  await advance(POLL_INTERVAL_MS * 4);
  expect(counts.overview).toBe(6);
  expect(refresh).toHaveBeenCalledTimes(3);
});
