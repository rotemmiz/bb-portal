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
import { labelFromParam, labelParam } from "./common";

const LABEL = "//app/foo:foo_test";

/** The label the /tests/health/$label route reads from `path`. */
async function labelAt(path: string): Promise<string> {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  const rootRoute = createRootRoute({ component: Outlet });
  const labelRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/tests/health/$label",
    component: function Label() {
      return <>{labelFromParam(labelRoute.useParams().label)}</>;
    },
  });
  const router = createRouter({
    routeTree: rootRoute.addChildren([labelRoute]),
    history: createMemoryHistory({ initialEntries: [path] }),
  });
  const container = document.createElement("div");
  const root = createRoot(container);
  await act(async () => {
    root.render(<RouterProvider router={router as never} />);
  });
  const text = container.textContent ?? "";
  act(() => root.unmount());
  return text;
}

test("a label survives the path, with no // left after one decoding", async () => {
  const router = createRouter({
    routeTree: createRootRoute(),
    history: createMemoryHistory(),
  });
  const href = router.buildLocation({
    to: "/tests/health/$label",
    params: { label: labelParam(LABEL) },
  } as never).href;
  expect(href).toBe("/tests/health/%252F%252Fapp%252Ffoo%253Afoo_test");
  // What an HTTP server routes on: no empty path segments to clean up.
  expect(decodeURIComponent(href)).not.toContain("//");

  expect(await labelAt(href)).toBe(LABEL);
});

test("a label encoded once in the path is read too", async () => {
  expect(await labelAt(`/tests/health/${encodeURIComponent(LABEL)}`)).toBe(
    LABEL,
  );
});
