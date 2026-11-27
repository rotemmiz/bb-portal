import { useEffect, useRef, useState } from "react";

/**
 * Calls `refresh` while `live` when `revision` changes, at most once every
 * `intervalMs`, and once more when `live` turns false so the final state is
 * shown. The first revision is not a change: whatever `refresh` reloads was
 * just loaded alongside it.
 */
export function useLiveRefresh(
  live: boolean,
  revision: unknown,
  refresh: (() => void) | undefined,
  intervalMs: number,
) {
  const refreshRef = useRef(refresh);
  useEffect(() => {
    refreshRef.current = refresh;
  });
  const seen = useRef(revision);
  const last = useRef(Date.now());
  const wasLive = useRef(live);
  const [pending, setPending] = useState(false);

  useEffect(() => {
    if (Object.is(revision, seen.current)) return;
    const first = seen.current === undefined;
    seen.current = revision;
    if (live && !first) setPending(true);
  }, [revision, live]);

  useEffect(() => {
    if (!pending || !live) return;
    const wait = Math.max(0, last.current + intervalMs - Date.now());
    const timer = setTimeout(() => {
      last.current = Date.now();
      setPending(false);
      refreshRef.current?.();
    }, wait);
    return () => clearTimeout(timer);
  }, [pending, live, intervalMs]);

  useEffect(() => {
    if (wasLive.current && !live) {
      last.current = Date.now();
      setPending(false);
      refreshRef.current?.();
    }
    wasLive.current = live;
  }, [live]);
}
