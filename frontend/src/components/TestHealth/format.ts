/** A date in the window, e.g. 2026-11-27 (UTC, like the daily rollups). */
export const formatDay = (t: string) => new Date(t).toISOString().slice(0, 10);
