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
import type { EChartsOption } from "@/components/charts/EChart";
import { POLL_INTERVAL_MS } from "@/components/TestInsights/constants";
import { TestSummaryPage } from ".";
import {
  GET_TEST_SUMMARY,
  TEST_SHARD_HISTORY,
  TEST_TARGET_HISTORY,
} from "./queries";

const charts = new Map<string, EChartsOption>();
vi.mock("@/components/charts/EChart", () => ({
  EChart: (props: { option: EChartsOption; label?: string }) => {
    charts.set(props.label ?? "", props.option);
    return null;
  },
}));
vi.mock("@/components/LogViewer/casGqlFileViewer", () => ({
  CasGqlFileViewer: (props: { title: string; file: { id: string } }) => (
    <div data-log={props.file.id}>{props.title}</div>
  ),
}));

const INVOCATION_ID = "00000000-0000-4000-8000-000000000001";
const TEST_SUMMARY_ID = "ts-this";
const TARGET_ID = "target-1";

function breakdown(queueMs: number, executionMs: number) {
  return {
    Name: "totalTime",
    DurationMillis: queueMs + executionMs,
    Children: [
      { Name: "queueTime", DurationMillis: queueMs },
      { Name: "executionWallTime", DurationMillis: executionMs },
    ],
  };
}

function result(
  shard: number,
  attempt: number,
  status: string,
  durationMs: number,
  queueMs: number | null = 500,
) {
  const id = `tr-${shard}-${attempt}`;
  return {
    __typename: "TestResult",
    id,
    run: 1,
    shard,
    attempt,
    status,
    statusDetails: null,
    testAttemptDurationInMs: durationMs,
    testAttemptStart: "2026-01-10T00:01:00Z",
    cachedLocally: false,
    cachedRemotely: false,
    exitCode: status === "PASSED" ? 0 : 1,
    strategy: "remote",
    hostname: shard === 1 ? "worker-a" : "",
    timingBreakdown: queueMs === null ? null : breakdown(queueMs, durationMs),
    testActionOutput: [
      {
        __typename: "File",
        id: `log-${id}`,
        filePath: { __typename: "FilePath", id: `fp-${id}`, path: "test.log" },
        digest: {
          __typename: "Digest",
          id: `d-${id}`,
          rev2InstanceName: "",
          digestFunction: "SHA256",
          hash: `hash-${id}`,
          sizeBytes: 100,
        },
      },
    ],
  };
}

// Shard 5 timed out and passed on retry; shard 6 has no timing breakdown.
const RESULTS = [
  result(1, 1, "PASSED", 195_000),
  result(2, 1, "PASSED", 67_000),
  result(3, 1, "PASSED", 133_000),
  result(4, 1, "PASSED", 182_000),
  result(5, 2, "PASSED", 160_000, 11_000),
  result(5, 1, "TIMEOUT", 300_000),
  result(6, 1, "PASSED", 95_000, null),
];
const TOTAL_MS = 1_132_000;

function summary({ complete = true, status = "FLAKY" } = {}) {
  return {
    getTestSummary: {
      __typename: "TestSummary",
      id: TEST_SUMMARY_ID,
      overallStatus: status,
      totalRunCount: 7,
      runCount: 1,
      attemptCount: 7,
      shardCount: 6,
      totalNumCached: 0,
      firstStartTime: "2026-01-10T00:01:00Z",
      lastStopTime: "2026-01-10T00:06:00Z",
      totalRunDurationInMs: TOTAL_MS,
      testResults: RESULTS,
      invocationTarget: {
        __typename: "InvocationTarget",
        id: "it-1",
        target: {
          __typename: "Target",
          id: TARGET_ID,
          targetKind: "java_test",
          label: "//pkg:ranking_test",
          aspect: "",
          instanceName: { __typename: "InstanceName", id: "in-1", name: "" },
        },
      },
    },
    getBazelInvocation: {
      __typename: "BazelInvocation",
      id: "inv-1",
      startedAt: "2026-01-10T00:00:00Z",
      bepCompleted: complete,
      exitCodeName: complete ? "SUCCESS" : null,
      connectionMetadata: null,
    },
  };
}

function point(
  id: string,
  day: number,
  status: string,
  durationMs: number,
  cached = false,
) {
  return {
    __typename: "TestRunPoint",
    invocationID: `00000000-0000-4000-8000-0000000000${String(day).padStart(2, "0")}`,
    testSummaryID: id,
    startedAt: `2026-01-${String(day).padStart(2, "0")}T00:00:00Z`,
    username: "dev",
    status,
    durationMs,
    cached,
    shardCount: 6,
    attemptCount: 7,
  };
}

// Newest first: one later run, this run (FLAKY), a cached run, three earlier.
const HISTORY = [
  point("ts-later", 11, "PASSED", 500_000),
  {
    ...point(TEST_SUMMARY_ID, 10, "FLAKY", TOTAL_MS),
    invocationID: INVOCATION_ID,
  },
  point("ts-cached", 9, "PASSED", 400_000, true),
  point("ts-p3", 8, "PASSED", 420_000),
  point("ts-p2", 7, "PASSED", 400_000),
  point("ts-p1", 6, "PASSED", 380_000),
];

const SHARD_HISTORY = [5, 6].flatMap((shard) =>
  [100_000, 120_000, 140_000].map((durationMs) => ({
    __typename: "ShardPoint",
    shard,
    attempt: 1,
    status: "PASSED",
    durationMs,
  })),
);

const vars = { invocationID: INVOCATION_ID, testSummaryID: TEST_SUMMARY_ID };
const historyVars = { targetID: TARGET_ID, invocationID: INVOCATION_ID };

// What the server answers for an unknown test summary: a null field next to
// the resolver's error.
const NOT_FOUND_ERROR = {
  message: "ent: test_summary not found",
  path: ["getTestSummary"],
};

function mocks({
  complete = true,
  status = "FLAKY",
  found = true,
  summaryFails = false,
  historyFails = false,
  history = HISTORY,
} = {}): MockLink.MockedResponse[] {
  const data = summary({ complete, status });
  return [
    {
      request: { query: GET_TEST_SUMMARY, variables: vars },
      ...(summaryFails
        ? { error: new Error("network down") }
        : {
            result: found
              ? { data }
              : {
                  data: { ...data, getTestSummary: null },
                  errors: [NOT_FOUND_ERROR],
                },
          }),
      maxUsageCount: Number.POSITIVE_INFINITY,
    },
    {
      request: { query: TEST_TARGET_HISTORY, variables: historyVars },
      ...(historyFails
        ? { error: new Error("history timed out") }
        : { result: { data: { testTargetHistory: history } } }),
      maxUsageCount: Number.POSITIVE_INFINITY,
    },
    {
      request: { query: TEST_SHARD_HISTORY, variables: historyVars },
      result: { data: { testShardHistory: SHARD_HISTORY } },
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
  charts.clear();
  container = document.createElement("div");
  document.body.appendChild(container);
  root = createRoot(container);
});

afterEach(() => {
  act(() => root.unmount());
  container.remove();
  vi.useRealTimers();
});

async function render(ui: ReactNode, responses: MockLink.MockedResponse[]) {
  const router = createRouter({
    routeTree: createRootRoute({
      component: () => ui,
      errorComponent: ({ error }) => <div data-error>{error.message}</div>,
    }),
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });
  await act(async () => {
    root.render(
      <MockedProvider mocks={responses}>
        <RouterProvider router={router as never} />
      </MockedProvider>,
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

function tile(title: string): { value: string; subtitle: string } {
  const found = [...container.querySelectorAll("[data-kpi]")].find(
    (t) => t.getAttribute("data-kpi") === title,
  );
  return {
    value: found?.querySelector("[data-kpi-value]")?.textContent ?? "",
    subtitle: found?.querySelector("[data-kpi-subtitle]")?.textContent ?? "",
  };
}

function notFound(details?: string): never {
  throw new Error(`not found: ${details}`);
}

const page = (
  <TestSummaryPage
    invocationId={INVOCATION_ID}
    testSummaryId={TEST_SUMMARY_ID}
    onNotFound={notFound}
  />
);
const runRows = () => [
  ...container.querySelectorAll("[data-section='runs'] tr.ant-table-row"),
];
const logTitle = () => container.querySelector("[data-log]")?.textContent ?? "";

test("shows this run against the history of the test", async () => {
  await render(page, mocks());
  await waitFor(() => runRows().length > 0 && charts.has("Shard spread"));

  expect(container.textContent).toContain("//pkg:ranking_test");
  expect(container.textContent).toContain("worker-a");
  expect(container.textContent).not.toContain("Live");

  // Usual = median of the three earlier uncached runs (400 s).
  expect(tile("This run vs usual")).toEqual({
    value: "2.8×",
    subtitle:
      "18m 52s · usual 6m 40s · none of its 3 recent runs were this far off",
  });
  expect(tile("Runs in the last 7 days")).toEqual({
    value: "6",
    subtitle: "1 served from cache",
  });
  // One FLAKY run out of five uncached runs with a status.
  expect(tile("Flaky rate")).toEqual({ value: "20%", subtitle: "1 of 5 runs" });
  expect(tile("Failure rate").value).toBe("0%");
  expect(tile("Slowest attempt")).toEqual({
    value: "5m 00s",
    subtitle: "shard 5 · attempt 1 · TIMEOUT",
  });
  expect(tile("Max queue time").value).toBe("11s");

  // The log viewer opens the first attempt that did not pass.
  expect(logTitle()).toContain("shard 5 · attempt 1");

  // Attempts without a timing breakdown are left out.
  const bars = charts.get("Where the time went") as {
    yAxis: { data: string[] };
  };
  expect(bars.yAxis.data).toHaveLength(6);
  expect(bars.yAxis.data).not.toContain("shard 6 · attempt 1");

  const rows = runRows();
  expect(rows).toHaveLength(6);
  expect(rows[1].textContent).toContain("this");
  expect(rows[0].textContent).toContain("later");
  expect(rows[0].textContent).toContain("+25%");
  expect(rows[2].textContent).toContain("CACHED");
  const link = rows[0].querySelector("a");
  expect(link?.getAttribute("href")).toBe(
    "/bazel-invocations/00000000-0000-4000-8000-000000000011/tests/ts-later",
  );
});

test("history chart marks this run and later runs", async () => {
  await render(page, mocks());
  await waitFor(() => charts.has("Run history"));
  const option = charts.get("Run history") as {
    series: {
      name: string;
      data: { id: string; itemStyle?: { opacity?: number } }[];
    }[];
  };
  const byName = Object.fromEntries(option.series.map((s) => [s.name, s.data]));
  expect(byName["this run"].map((d) => d.id)).toEqual([TEST_SUMMARY_ID]);
  expect(byName.cached.map((d) => d.id)).toEqual(["ts-cached"]);
  const later = byName.passed.find((d) => d.id === "ts-later");
  expect(later?.itemStyle?.opacity).toBe(0.5);
  const earlier = byName.passed.find((d) => d.id === "ts-p1");
  expect(earlier?.itemStyle?.opacity).toBeUndefined();
});

test("shard spread overlays this run on the passed attempts per shard", async () => {
  await render(page, mocks());
  await waitFor(() => charts.has("Shard spread"));
  const option = charts.get("Shard spread") as {
    xAxis: { data: string[] };
    series: { data: unknown[] }[];
  };
  expect(option.xAxis.data).toEqual(
    [1, 2, 3, 4, 5, 6].map((s) => `shard ${s}`),
  );
  expect(option.series[0].data[4]).toEqual([100, 110, 120, 130, 140]);
  expect(option.series[1].data).toHaveLength(7);
});

test("clicking an attempt opens its log", async () => {
  await render(page, mocks());
  await waitFor(() => logTitle() !== "");
  const tile = container.querySelector<HTMLElement>("[data-attempt='tr-2-1']");
  await act(async () => tile?.click());
  expect(logTitle()).toContain("shard 2 · attempt 1");
  expect(tile?.getAttribute("aria-pressed")).toBe("true");
});

test("keeps the run details when the history cannot be loaded", async () => {
  await render(page, mocks({ historyFails: true }));
  await waitFor(
    () => container.textContent?.includes("history timed out") ?? false,
  );
  expect(container.textContent).toContain("History is unavailable");
  expect(tile("Flaky rate").value).toBe("—");
  expect(tile("Slowest attempt").value).toBe("5m 00s");
  expect(logTitle()).toContain("shard 5 · attempt 1");
});

test("shows Live while the invocation runs", async () => {
  await render(page, mocks({ complete: false }));
  await waitFor(() => tile("Slowest attempt").value !== "");
  expect(container.textContent).toContain("Live");
});

test("an unknown test summary is not found", async () => {
  await render(page, mocks({ found: false }));
  await waitFor(() => container.querySelector("[data-error]") !== null);
  expect(container.querySelector("[data-error]")?.textContent).toBe(
    "not found: ent: test_summary not found",
  );
  expect(container.querySelector("[data-kpi]")).toBeNull();
});

test("a failed request is an error, not a missing test", async () => {
  await render(page, mocks({ summaryFails: true }));
  await waitFor(() => container.textContent?.includes("network down") ?? false);
  expect(container.textContent).toContain("Could not load the test");
  expect(container.querySelector("[data-error]")).toBeNull();
});

test("keeps the test summary's own numbers", async () => {
  await render(page, mocks());
  await waitFor(() => tile("Slowest attempt").value !== "");
  const facts = Object.fromEntries(
    [...container.querySelectorAll(".ant-descriptions-item")].map((item) => [
      item.querySelector(".ant-descriptions-item-label")?.textContent,
      item.querySelector(".ant-descriptions-item-content")?.textContent,
    ]),
  );
  expect(facts).toMatchObject({
    "Instance Name": "-",
    "Target Kind": "java_test",
    "Target Aspect": "-",
    Cached: "Not cached",
    "Total duration": "18m 52s",
    "Total run count": "7",
    Runs: "1",
    Attempts: "7",
    Shards: "6",
    "Runs cached": "0",
  });
  // The per-attempt result columns, including the cache location.
  const headers = [...container.querySelectorAll("th")].map(
    (th) => th.textContent,
  );
  expect(headers).toEqual(expect.arrayContaining(["Cached", "Exit code"]));
});

test("an empty status is running while live and no result once finished", async () => {
  const history = [
    { ...HISTORY[1], status: "" },
    { ...point("ts-p0", 5, "", 300_000) },
    ...HISTORY.slice(2),
  ];
  await render(page, mocks({ complete: false, status: "", history }));
  await waitFor(() => runRows().length > 0);
  const header = container.querySelector("h2")?.parentElement;
  expect(header?.textContent).toContain("Running");
  expect(runRows()[0].textContent).toContain("Running");
  expect(runRows()[1].textContent).toContain("No result");

  act(() => root.unmount());
  root = createRoot(container);
  await render(page, mocks({ complete: true, status: "", history }));
  await waitFor(() => runRows().length > 0);
  expect(container.querySelector("h2")?.parentElement?.textContent).toContain(
    "No result",
  );
  expect(runRows()[0].textContent).toContain("No result");
  expect(container.textContent).not.toContain("Status Unknown");
});

test("fetches the history once more when the invocation finishes", async () => {
  vi.useFakeTimers();
  let summaries = 0;
  let finished = false;
  let historyRequests = 0;
  const client = new ApolloClient({
    cache: new InMemoryCache(),
    link: new ApolloLink((operation) => {
      return new Observable((observer) => {
        let data: Record<string, unknown>;
        if (operation.operationName === "GetTestSummary") {
          // Live on the first response, finished from the second on.
          data = summary({ complete: summaries > 0 });
          finished = summaries > 0;
          summaries++;
        } else if (operation.operationName === "TestTargetHistory") {
          historyRequests++;
          // This run's point has no status until the invocation finished.
          const status = finished ? "FLAKY" : "";
          data = {
            testTargetHistory: HISTORY.map((p) =>
              p.testSummaryID === TEST_SUMMARY_ID ? { ...p, status } : p,
            ),
          };
        } else {
          data = { testShardHistory: SHARD_HISTORY };
        }
        observer.next({ data });
        observer.complete();
      });
    }),
  });
  const router = createRouter({
    routeTree: createRootRoute({ component: () => page }),
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });
  const advance = (ms: number) =>
    act(async () => {
      await vi.advanceTimersByTimeAsync(ms);
    });
  await act(async () => {
    root.render(
      <ApolloProvider client={client}>
        <RouterProvider router={router as never} />
      </ApolloProvider>,
    );
  });
  await advance(100);
  expect(container.textContent).toContain("Live");
  expect(tile("Flaky rate").value).toBe("0%");

  // The summary poll finds the invocation finished; polling stops.
  await advance(POLL_INTERVAL_MS);
  await advance(100);
  expect(container.textContent).not.toContain("Live");
  expect(tile("Flaky rate").value).toBe("20%");
  const requests = historyRequests;
  await advance(POLL_INTERVAL_MS * 3);
  expect(historyRequests).toBe(requests);
  vi.useRealTimers();
});

test("the runs table opens on the page that holds this run", async () => {
  const later = Array.from({ length: 25 }, (_, i) => ({
    ...point(`ts-later-${i}`, 20, "PASSED", 400_000),
    startedAt: `2026-01-20T00:${String(59 - i).padStart(2, "0")}:00Z`,
  }));
  await render(page, mocks({ history: [...later, ...HISTORY] }));
  await waitFor(() => runRows().length > 0);
  expect(runRows().some((r) => r.textContent?.includes("this"))).toBe(true);
});
