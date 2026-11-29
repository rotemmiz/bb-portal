import type { MockLink } from "@apollo/client/testing";
import { MockedProvider } from "@apollo/client/testing/react";
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
  useNavigate,
} from "@tanstack/react-router";
import { act } from "react";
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
import {
  parseTestHealthSearch,
  TestHealthPage,
  type TestHealthSearch,
} from ".";
import {
  BAR_TEST,
  BAZ_TEST,
  FOO_TEST,
  SHARED_FINGERPRINT,
  testHealthResponse,
} from "./fixtures";
import { TEST_HEALTH } from "./queries";

vi.mock("@/components/charts/EChart", () => ({ EChart: () => null }));

let root: Root;
let container: HTMLDivElement;
// The state of the memory router the page is rendered in.
let router: { state: { location: { search: unknown } } };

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
});

function mock(
  variables: Record<string, unknown>,
  data: ReturnType<typeof testHealthResponse>,
): MockLink.MockedResponse {
  return {
    request: { query: TEST_HEALTH, variables },
    result: { data },
    maxUsageCount: Number.POSITIVE_INFINITY,
  };
}

/**
 * Renders the page at `url` in a memory router whose root route keeps the
 * search params the way the /tests/health route does.
 */
async function renderAt(url: string, responses: MockLink.MockedResponse[]) {
  const rootRoute = createRootRoute({
    validateSearch: (s: Record<string, unknown>) => parseTestHealthSearch(s),
    component: function Page() {
      const search = rootRoute.useSearch() as TestHealthSearch;
      const navigate = useNavigate();
      return (
        <TestHealthPage
          search={search}
          onSearchChange={(patch) =>
            navigate({
              to: ".",
              search: (prev: TestHealthSearch) => ({ ...prev, ...patch }),
            } as never)
          }
        />
      );
    },
  });
  const memoryRouter = createRouter({
    routeTree: rootRoute,
    history: createMemoryHistory({ initialEntries: [url] }),
  });
  router = memoryRouter;
  await act(async () => {
    root.render(
      <MockedProvider mocks={responses}>
        <RouterProvider router={memoryRouter as never} />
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

const text = () => container.textContent ?? "";
const search = () => router.state.location.search as TestHealthSearch;

function tab(name: string): HTMLElement {
  const found = [...container.querySelectorAll<HTMLElement>("[role=tab]")].find(
    (t) => t.textContent?.startsWith(name),
  );
  if (!found) throw new Error(`no tab ${name}`);
  return found;
}

async function click(el: Element) {
  await act(async () => {
    (el as HTMLElement).click();
  });
}

test("tab counts show the totals, not the capped list lengths", async () => {
  const response = testHealthResponse();
  response.testHealth.totals = {
    ...response.testHealth.totals,
    sharedProblems: 250,
    flakyLabels: 340,
    crashingLabels: 120,
  };
  await renderAt("/", [mock({ windowDays: 14 }, response)]);
  await waitFor(() => text().includes("Shared problems"));

  const tabs = [...container.querySelectorAll("[role=tab]")].map(
    (t) => t.textContent,
  );
  expect(tabs).toEqual([
    "Shared problems, 250",
    "Slow, 2",
    "Flaky, 340",
    "Crashes, 120",
    "Errors & bad exceptions, 1",
  ]);
});

test("renders the tabs from the response", async () => {
  await renderAt("/", [mock({ windowDays: 14 }, testHealthResponse())]);
  await waitFor(() => text().includes("Shared problems"));

  const tabs = [...container.querySelectorAll("[role=tab]")].map(
    (t) => t.textContent,
  );
  expect(tabs).toEqual([
    "Shared problems, 1",
    "Slow, 2",
    "Flaky, 1",
    "Crashes, 1",
    "Errors & bad exceptions, 1",
  ]);
  // The shared tab is the default when logs are scanned.
  expect(text()).toContain(SHARED_FINGERPRINT.message);
  expect(text()).toContain("42");

  await click(tab("Slow"));
  await waitFor(() => text().includes(FOO_TEST));
  expect(search().tab).toBe("slow");
  expect(text()).toContain(BAR_TEST);
  expect(text()).toContain("Slowed down");
  const link = [...container.querySelectorAll("a")].find(
    (a) => a.textContent === FOO_TEST,
  );
  expect(link?.getAttribute("href")).toBe(
    "/tests/health/target?label=%2F%2Fapp%2Ffoo%3Afoo_test&source=main&windowDays=14",
  );

  await click(tab("Flaky"));
  await waitFor(() => text().includes(BAR_TEST));
  expect(search().tab).toBe("flaky");

  await click(tab("Crashes"));
  await waitFor(() => text().includes(BAZ_TEST));
  expect(search().tab).toBe("crashes");

  await click(tab("Errors"));
  await waitFor(() => text().includes("java.lang.NullPointerException"));
  expect(search().tab).toBe("errors");
});

test("shows the tab from the URL", async () => {
  await renderAt("/?tab=crashes", [
    mock({ windowDays: 14 }, testHealthResponse()),
  ]);
  await waitFor(() => text().includes(BAZ_TEST));
  expect(tab("Crashes").getAttribute("aria-selected")).toBe("true");
});

test("explains that the logs of the source are not scanned", async () => {
  await renderAt("/?tab=errors", [
    mock({ windowDays: 14 }, testHealthResponse({ logScanning: false })),
  ]);
  await waitFor(() =>
    text().includes("Test logs of this source are not scanned"),
  );
  expect(text()).not.toContain("No test-specific errors");

  await click(tab("Shared problems"));
  await waitFor(() => search().tab === "shared");
  expect(text()).toContain("Test logs of this source are not scanned");
  expect(text()).not.toContain("No shared problems");
});

test("defaults to the slow tab when logs are not scanned", async () => {
  await renderAt("/", [
    mock({ windowDays: 14 }, testHealthResponse({ logScanning: false })),
  ]);
  await waitFor(() => text().includes(FOO_TEST));
  expect(tab("Slow").getAttribute("aria-selected")).toBe("true");
  // No counts that would read as healthy on the tabs without log findings.
  expect(tab("Shared problems").textContent).toBe("Shared problems");
  expect(tab("Errors").textContent).toBe("Errors & bad exceptions");
});

test("the source selector defaults to the source of the response", async () => {
  await renderAt("/", [
    mock({ windowDays: 14 }, testHealthResponse({ source: "main" })),
    mock(
      { windowDays: 14, source: "branch" },
      testHealthResponse({ source: "branch" }),
    ),
  ]);
  await waitFor(() => text().includes("Shared problems"));
  const selector = container.querySelector("[data-source-select]");
  expect(selector?.textContent).toBe("main");
  // No source is in the URL until one is chosen.
  expect(search().source).toBeUndefined();
});

test("keeps the path prefix in the URL", async () => {
  await renderAt("/?pathPrefix=%2F%2Fapp", [
    mock(
      { windowDays: 14, pathPrefix: "//app" },
      testHealthResponse({ labelPrefix: "//app/foo" }),
    ),
    mock(
      { windowDays: 14, pathPrefix: "//lib" },
      testHealthResponse({ labelPrefix: "//lib/foo" }),
    ),
  ]);
  await waitFor(() => text().includes("Shared problems"));
  const input = container.querySelector<HTMLInputElement>(
    "[data-path-prefix] input",
  );
  expect(input?.value).toBe("//app");

  await act(async () => {
    if (!input) return;
    const setValue = Object.getOwnPropertyDescriptor(
      HTMLInputElement.prototype,
      "value",
    )?.set;
    setValue?.call(input, "//lib");
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await act(async () => {
    input?.dispatchEvent(
      new KeyboardEvent("keydown", { key: "Enter", bubbles: true }),
    );
  });
  await waitFor(() => search().pathPrefix === "//lib");
  expect(search().pathPrefix).toBe("//lib");

  await click(tab("Errors"));
  await waitFor(() => text().includes("//lib/foo:foo_test"));
  expect(search()).toEqual({ pathPrefix: "//lib", tab: "errors" });
});

test("copies a finding as a task", async () => {
  const writeText = vi.fn(async (_: string) => {});
  vi.stubGlobal("navigator", { ...navigator, clipboard: { writeText } });
  await renderAt("/", [mock({ windowDays: 14 }, testHealthResponse())]);
  await waitFor(() => text().includes(SHARED_FINGERPRINT.message));

  const expand = container.querySelector("[data-expand-row]");
  expect(expand).not.toBeNull();
  if (expand) await click(expand);
  await waitFor(() => text().includes("Copy as task"));
  const button = [...container.querySelectorAll("button")].find((b) =>
    b.textContent?.includes("Copy as task"),
  );
  if (button) await click(button);
  await waitFor(() => writeText.mock.calls.length > 0);
  expect(writeText.mock.calls[0][0]).toContain(
    "# Fix shared problem: `Failed to get host name`",
  );
  await waitFor(
    () => document.body.textContent?.includes("Task copied") ?? false,
  );
  expect(document.body.textContent).toContain("Task copied");
  vi.stubGlobal("navigator", { ...navigator, clipboard: undefined });
});

test("shows the task to copy by hand without a clipboard", async () => {
  vi.stubGlobal("navigator", { ...navigator, clipboard: undefined });
  await renderAt("/?tab=errors", [
    mock({ windowDays: 14 }, testHealthResponse()),
  ]);
  await waitFor(() => text().includes("java.lang.NullPointerException"));
  const expand = container.querySelector("[data-expand-row]");
  if (expand) await click(expand);
  await waitFor(() => text().includes("Copy as task"));
  const button = [...container.querySelectorAll("button")].find((b) =>
    b.textContent?.includes("Copy as task"),
  );
  if (button) await click(button);
  await waitFor(() => container.querySelector("textarea") !== null);
  expect(container.querySelector("textarea")?.value).toContain(
    `# Fix \`java.lang.NullPointerException\` in \`${FOO_TEST}\``,
  );
});

test("explains when there is no data", async () => {
  await renderAt("/", [
    mock({ windowDays: 14 }, testHealthResponse({ source: null, sources: [] })),
  ]);
  await waitFor(() => text().includes("No test health data"));
  expect(text()).toContain("No test health data");
});
