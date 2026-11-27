import { useCallback, useRef, useState } from "react";

/**
 * Data loaded elsewhere (e.g. by a route loader) that can be reloaded in
 * place. A reload replaces `base` until `base` itself changes: a newer
 * `base` wins, and a reload that started before it is dropped. A failed
 * reload keeps what is shown.
 */
export function useRefreshedData<T>(
  base: T,
  load: () => Promise<T>,
): [T, () => void] {
  const [refreshed, setRefreshed] = useState<{ base: T; data: T }>();
  const baseRef = useRef(base);
  baseRef.current = base;
  const loadRef = useRef(load);
  loadRef.current = load;
  const reload = useCallback(() => {
    const from = baseRef.current;
    loadRef
      .current()
      .then((data) => {
        if (baseRef.current === from) setRefreshed({ base: from, data });
      })
      .catch(() => {});
  }, []);
  return [refreshed?.base === base ? refreshed.data : base, reload];
}
