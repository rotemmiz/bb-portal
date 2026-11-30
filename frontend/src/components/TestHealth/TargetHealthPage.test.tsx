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
import {
  FOO_TEST,
  NPE_FINGERPRINT,
  SHARED_FINGERPRINT,
  targetHealthResponse,
} from "./fixtures";
import { TARGET_HEALTH } from "./queries";
import { TargetHealthPage } from "./TargetHealthPage";

type ChartProps = {
  label?: string;
  option: EChartsOption;
  onEvents?: Record<string, (p: unknown) => void>;
};
const charts: ChartProps[] = [];
vi.mock("@/components/charts/EChart", () => ({
  EChart: (p: ChartProps) => {
    charts.push(p);
    return null;
  },
}));

let root: Root;
let container: HTMLDivElement;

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
  charts.length = 0;
  container = document.createElement("div");
  document.body.appendChild(container);
  root = createRoot(container);
});

afterEach(() => {
  act(() => root.unmount());
  container.remove();
});

let router: { state: { location: { pathname: string } } };

function withRouter(ui: ReactNode) {
  router = createRouter({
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

async function waitFor(check: () => boolean, timeoutMs = 2000) {
  const end = Date.now() + timeoutMs;
  while (!check() && Date.now() < end) {
    await act(async () => {
      await new Promise((r) => setTimeout(r, 10));
    });
  }
}

function mock(data: Record<string, unknown>): MockLink.MockedResponse {
  return {
    request: {
      query: TARGET_HEALTH,
      variables: { label: FOO_TEST, windowDays: 14 },
    },
    result: { data },
    maxUsageCount: Number.POSITIVE_INFINITY,
  };
}

const text = () => container.textContent ?? "";

type Series = { name: string; data: { value: unknown[] }[] };

test("plots each run, and opens its build on click", async () => {
  await render(<TargetHealthPage label={FOO_TEST} />, [
    mock(targetHealthResponse()),
  ]);
  await waitFor(() => text().includes(NPE_FINGERPRINT.message));

  const chart = charts.findLast((c) => c.label === "Runs");
  expect(chart).toBeDefined();
  const option = chart?.option as { series: Series[] };
  const series = Object.fromEntries(
    option.series.map((s) => [s.name, s.data.map((p) => p.value)]),
  );
  expect(series["Crashed or timed out"]).toEqual([
    [
      Date.parse("2026-11-27T10:30:00Z"),
      125,
      "00000000-0000-4000-8000-000000000009",
      0,
    ],
  ]);
  expect(series.Passed).toHaveLength(2);
  expect(series.Flaky).toHaveLength(1);
  expect(series.Failed).toHaveLength(1);
  expect(series["Did not run"]).toHaveLength(1);
  expect(text()).not.toContain("Only the most recent");
  expect(text()).not.toContain("cached");

  await act(async () => {
    chart?.onEvents?.click({
      seriesType: "scatter",
      value: series["Crashed or timed out"][0],
    });
  });
  await waitFor(() => router.state.location.pathname !== "/");
  expect(router.state.location.pathname).toBe(
    "/bazel-invocations/00000000-0000-4000-8000-000000000009",
  );
});

test("says when only the most recent runs are shown, and how many were cached", async () => {
  await render(<TargetHealthPage label={FOO_TEST} />, [
    mock(targetHealthResponse({ runsTruncated: true, cachedRuns: 412 })),
  ]);
  await waitFor(() => text().includes(NPE_FINGERPRINT.message));
  expect(text()).toContain("Only the most recent 6 runs are shown.");
  expect(text()).toContain("412 cached runs are not shown.");
});

test("lists the fingerprints, with shared ones tagged", async () => {
  await render(<TargetHealthPage label={FOO_TEST} />, [
    mock(targetHealthResponse()),
  ]);
  await waitFor(() => text().includes(NPE_FINGERPRINT.message));

  const rows = [...container.querySelectorAll("tr.ant-table-row")];
  expect(rows).toHaveLength(2);
  expect(rows[0].textContent).toContain(NPE_FINGERPRINT.exceptionType);
  expect(rows[0].textContent).not.toContain("Shared");
  expect(rows[0].textContent).toContain("Bug");
  expect(rows[1].textContent).toContain(SHARED_FINGERPRINT.message);
  expect(rows[1].textContent).toContain("Shared");

  const latest = [...container.querySelectorAll("a")].find(
    (a) => a.textContent === "Latest run",
  );
  expect(latest?.getAttribute("href")).toBe(
    "/bazel-invocations/00000000-0000-4000-8000-000000000007/tests/test-summary-7",
  );
  const history = [...container.querySelectorAll("a")].find(
    (a) => a.textContent === "Test history",
  );
  expect(history?.getAttribute("href")).toBe("/targets/target-7/tests");
});

test("leaves out the latest run link when no run is kept", async () => {
  await render(<TargetHealthPage label={FOO_TEST} />, [
    mock(targetHealthResponse({ latest: false })),
  ]);
  await waitFor(() => text().includes(NPE_FINGERPRINT.message));
  expect(text()).not.toContain("Latest run");
});

test("explains when the test has no data in the window", async () => {
  await render(<TargetHealthPage label={FOO_TEST} />, [
    mock({
      targetHealth: null,
      findTestSummaries: {
        __typename: "TestSummaryConnection",
        edges: [],
      },
    }),
  ]);
  await waitFor(() => text().includes("No test health data"));
  expect(text()).toContain("No test health data for this test");
});

test("says logs are not scanned instead of an empty list", async () => {
  await render(<TargetHealthPage label={FOO_TEST} />, [
    mock(targetHealthResponse({ logScanning: false })),
  ]);
  await waitFor(() =>
    text().includes("Test logs of this source are not scanned"),
  );
  expect(text()).toContain("Test logs of this source are not scanned");
  expect(text()).not.toContain("No errors found in the logs");
  expect(container.querySelectorAll("tr.ant-table-row")).toHaveLength(0);
});

test("says no errors were found when logs are scanned", async () => {
  const data = targetHealthResponse();
  data.targetHealth.fingerprints = [];
  await render(<TargetHealthPage label={FOO_TEST} />, [mock(data)]);
  await waitFor(() => text().includes("No errors found in the logs"));
  expect(text()).not.toContain("Test logs of this source are not scanned");
});

test("shows the summed run time as the test time", async () => {
  const data = targetHealthResponse();
  // Not the median times the runs (12 × 90 s = 18m), which only
  // approximates it.
  if (data.targetHealth.slow) data.targetHealth.slow.totalMs = 1_000_000;
  await render(<TargetHealthPage label={FOO_TEST} />, [mock(data)]);
  await waitFor(() => text().includes("Test time"));
  const tile = [...container.querySelectorAll("*")]
    .filter((e) => e.textContent?.startsWith("Test time"))
    .at(0);
  expect(tile?.textContent).toContain("16m 40s");
  expect(tile?.textContent).toContain("sum of all runs");
  expect(tile?.textContent).not.toContain("median × runs");
});
