/** A run is "slower" when it exceeds the baseline median by this factor... */
export const SLOWER_RATIO = 1.5;
/** ...and by at least this many milliseconds. */
export const MIN_ABS_DELTA_MS = 5000;
/** Minimum number of historical runs before a baseline is trusted. */
export const MIN_BASELINE_RUNS = 3;
/** Polling interval for live views. */
export const POLL_INTERVAL_MS = 5000;
/** Minimum time between refreshes of a test table below a live view. */
export const TABLE_REFRESH_MS = 10_000;

export const STATUS_COLORS = {
  PASSED: "#1f9d55",
  FLAKY: "#d18a00",
  FAILED: "#e5484d",
  TIMEOUT: "#e5484d",
  CRASHED: "#8e4ec6",
  CACHED: "#adb5bd",
  RUNNING: "#2f6fed",
  NO_RESULT: "#ced4da",
} as const;
