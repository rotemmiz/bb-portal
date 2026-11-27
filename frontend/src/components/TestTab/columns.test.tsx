import { act, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { expect, test } from "vitest";
import { CacheLocation } from "../CacheLocationTag";
import { getColumns, type TestTabRowType } from "./columns";

function statusText(status: string, live: boolean): string {
  const column = getColumns("inv", undefined, live).find(
    (c) => c.key === "overallStatus",
  );
  const record = {
    id: "ts",
    overallStatus: status,
    cacheLocation: CacheLocation.NotCached,
  } as unknown as TestTabRowType;
  const node = column?.render?.(undefined, record, 0) as ReactNode;
  const container = document.createElement("div");
  const root = createRoot(container);
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  act(() => root.render(node));
  const text = container.textContent ?? "";
  act(() => root.unmount());
  return text;
}

test("a test without a status is running while the invocation is live", () => {
  expect(statusText("", true)).toBe("Running");
});

test("a test without a status has no result once the invocation ended", () => {
  expect(statusText("", false)).toBe("No result");
});

test("a test with a status keeps it", () => {
  expect(statusText("PASSED", true)).toBe("Passed");
});
