import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  Outlet,
  RouterProvider,
} from "@tanstack/react-router";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, test } from "vitest";
import { targetSearchSchema } from "./common";
import { targetHealthUrl } from "./copyAsTask";

const LABEL = "//app/foo:foo_test";

/** A router with the /tests/health/target route, at `path`. */
function targetRouter(path: string) {
  const rootRoute = createRootRoute({ component: Outlet });
  const targetRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/tests/health/target",
    validateSearch: (s: Record<string, unknown>) => targetSearchSchema.parse(s),
    component: function Target() {
      return <>{targetRoute.useSearch().label ?? "no label"}</>;
    },
  });
  return createRouter({
    routeTree: rootRoute.addChildren([targetRoute]),
    history: createMemoryHistory({ initialEntries: [path] }),
  });
}

/** The label the target route reads at `path`. */
async function labelAt(path: string): Promise<string> {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  const router = targetRouter(path);
  const container = document.createElement("div");
  const root = createRoot(container);
  await act(async () => {
    root.render(<RouterProvider router={router as never} />);
  });
  const text = container.textContent ?? "";
  act(() => root.unmount());
  return text;
}

test("a label with //, / and : round-trips through the search param", async () => {
  const href = targetRouter("/").buildLocation({
    to: "/tests/health/target",
    search: { label: LABEL },
  } as never).href;
  // Encoded once, in the query: the path has nothing for a server to clean.
  expect(href).toBe("/tests/health/target?label=%2F%2Fapp%2Ffoo%3Afoo_test");
  expect(href).not.toContain("%25");

  expect(await labelAt(href)).toBe(LABEL);
});

test("the URL of a copied task opens the same label", async () => {
  const url = new URL(
    targetHealthUrl("https://portal.example.com", LABEL, "main", 14),
  );
  expect(url.pathname).toBe("/tests/health/target");
  expect(url.search).not.toContain("%25");
  expect(await labelAt(`${url.pathname}${url.search}`)).toBe(LABEL);
});

test("a missing or empty label is no label, not an error", async () => {
  expect(await labelAt("/tests/health/target")).toBe("no label");
  expect(await labelAt("/tests/health/target?label=")).toBe("no label");
});
