import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { useLiveRefresh } from "./useLiveRefresh";
import { useRefreshedData } from "./useRefreshedData";

const INTERVAL = 10_000;
let root: Root;
const refresh = vi.fn();

function Probe({ live, revision }: { live: boolean; revision: unknown }) {
  useLiveRefresh(live, revision, refresh, INTERVAL);
  return null;
}

const render = (live: boolean, revision: unknown) =>
  act(async () => root.render(<Probe live={live} revision={revision} />));
const advance = (ms: number) =>
  act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });

beforeEach(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  vi.useFakeTimers();
  refresh.mockReset();
  root = createRoot(document.createElement("div"));
});

afterEach(async () => {
  await act(async () => root.unmount());
  vi.useRealTimers();
});

test("does not refresh for the first revision", async () => {
  await render(true, undefined);
  await render(true, "r1");
  await advance(INTERVAL * 2);
  expect(refresh).not.toHaveBeenCalled();
});

test("refreshes on changes while live, at most once per interval", async () => {
  await render(true, "r1");
  await advance(1000);
  await render(true, "r2");
  await advance(INTERVAL - 2000);
  expect(refresh).not.toHaveBeenCalled();
  await render(true, "r3");
  await advance(1000);
  expect(refresh).toHaveBeenCalledTimes(1);

  // No change since: no refresh.
  await advance(INTERVAL * 2);
  expect(refresh).toHaveBeenCalledTimes(1);

  // A change long after the last refresh is picked up right away.
  await render(true, "r4");
  await advance(0);
  expect(refresh).toHaveBeenCalledTimes(2);
});

test("refreshes once when live turns false", async () => {
  await render(true, "r1");
  await render(true, "r2");
  await render(false, "r3");
  await advance(0);
  expect(refresh).toHaveBeenCalledTimes(1);
  // The pending refresh for r2 is dropped, and nothing more happens.
  await advance(INTERVAL * 2);
  await render(false, "r4");
  await advance(INTERVAL * 2);
  expect(refresh).toHaveBeenCalledTimes(1);
});

test("never refreshes when never live", async () => {
  await render(false, "r1");
  await render(false, "r2");
  await advance(INTERVAL * 2);
  expect(refresh).not.toHaveBeenCalled();
});

let shown: string;
let reload: () => void;
function DataProbe({
  base,
  load,
}: {
  base: string;
  load: () => Promise<string>;
}) {
  [shown, reload] = useRefreshedData(base, load);
  return null;
}

test("useRefreshedData shows reloads until the base changes", async () => {
  let resolve: (v: string) => void = () => {};
  const load = () =>
    new Promise<string>((r) => {
      resolve = r;
    });
  const renderData = (base: string) =>
    act(async () => root.render(<DataProbe base={base} load={load} />));

  await renderData("loader-1");
  expect(shown).toBe("loader-1");
  await act(async () => reload());
  await act(async () => resolve("reload-1"));
  expect(shown).toBe("reload-1");

  // A reload in flight when the base changes is dropped.
  await act(async () => reload());
  await renderData("loader-2");
  await act(async () => resolve("stale"));
  expect(shown).toBe("loader-2");

  // A failed reload keeps what is shown.
  await act(async () => reload());
  const failing = vi.fn(() => Promise.reject(new Error("down")));
  await act(async () =>
    root.render(<DataProbe base="loader-2" load={failing} />),
  );
  await act(async () => reload());
  expect(failing).toHaveBeenCalled();
  expect(shown).toBe("loader-2");
});
