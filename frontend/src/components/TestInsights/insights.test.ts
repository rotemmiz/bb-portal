import { describe, expect, it } from "vitest";
import {
  binConcurrency,
  classify,
  escapeHtml,
  extractTimingBreakdown,
  formatCount,
  formatDelta,
  formatDurationMs,
  median,
  noiseProbability,
  robustZ,
  statusBucket,
  unusualRunsCount,
} from "./insights";

const base = { medianMs: 30000, runCount: 5 };

describe("classify", () => {
  it("flags slower, faster and same", () => {
    expect(classify(90000, base, false)).toBe("slower");
    expect(classify(31000, base, false)).toBe("same");
    expect(classify(6000, { medianMs: 3000, runCount: 5 }, false)).toBe("same");
    expect(classify(10000, base, false)).toBe("faster");
  });
  it("returns none without a usable baseline", () => {
    expect(classify(90000, { medianMs: 30000, runCount: 2 }, false)).toBe(
      "none",
    );
    expect(classify(null, base, false)).toBe("none");
    expect(classify(90000, { medianMs: 0, runCount: 5 }, false)).toBe("none");
    expect(classify(90000, undefined, false)).toBe("none");
    expect(classify(90000, base, true)).toBe("none");
  });
});

describe("noiseProbability", () => {
  it("is the leave-one-out share of runs the rule flags", () => {
    // 30 s vs the median of the other three (10 s) is slower; each 10 s run
    // vs the median of {10, 10, 30} s (10 s) is not.
    expect(noiseProbability([10000, 10000, 10000, 30000], "slower")).toBe(0.25);
    expect(noiseProbability([10000, 10000, 10000, 30000], "faster")).toBe(0);
    expect(noiseProbability([30000, 30000, 30000, 10000], "faster")).toBe(0.25);
  });
  it("is zero when all runs are equal", () => {
    expect(noiseProbability([20000, 20000, 20000, 20000], "slower")).toBe(0);
  });
  it("needs enough runs", () => {
    expect(noiseProbability([10000, 10000], "slower")).toBeNull();
  });
  it("matches recomputing the median without each run", () => {
    let seed = 1;
    const next = () => {
      seed = (seed * 16807) % 2147483647;
      return seed;
    };
    for (let n = 3; n <= 20; n++) {
      const recent = Array.from({ length: n }, () => (next() % 60) * 1000);
      for (const direction of ["slower", "faster"] as const) {
        const naive = recent.filter((d, j) => {
          const m = median(recent.filter((_, i) => i !== j)) ?? 0;
          return classify(d, { medianMs: m, runCount: n }, false) === direction;
        }).length;
        expect(noiseProbability(recent, direction)).toBeCloseTo(naive / n);
      }
    }
  });
});

describe("unusualRunsCount", () => {
  const recent = [10000, 10000, 10000, 30000];
  it("counts the runs that were as far off by the same rule", () => {
    expect(unusualRunsCount(90000, recent, "slower")).toEqual({ k: 1, n: 4 });
    expect(unusualRunsCount(1000, [30000, 30000, 30000], "faster")).toEqual({
      k: 0,
      n: 3,
    });
  });
  it("is null when this run is not off in that direction", () => {
    expect(unusualRunsCount(11000, recent, "slower")).toBeNull();
    expect(unusualRunsCount(90000, recent, "faster")).toBeNull();
  });
  it("needs enough runs", () => {
    expect(unusualRunsCount(90000, [10000, 10000], "slower")).toBeNull();
  });
});

describe("robustZ", () => {
  it("floors the spread at 5% of the median", () => {
    // MAD is 0, so the scale is 0.05 · 30 s = 1.5 s.
    expect(robustZ(90000, [30000, 30000, 30000, 40000, 20000])).toBe(40);
  });
  it("scales by the median absolute deviation", () => {
    // Median 30 s, MAD 10 s: scale 14.826 s.
    expect(robustZ(60000, [10000, 20000, 30000, 40000, 50000])).toBeCloseTo(
      30000 / 14826,
    );
  });
  it("is null without a usable baseline", () => {
    expect(robustZ(90000, [30000, 30000])).toBeNull();
    expect(robustZ(90000, [0, 0, 0])).toBeNull();
  });
});

describe("statusBucket", () => {
  it("maps statuses", () => {
    expect(statusBucket("", false, false)).toBe("running");
    expect(statusBucket("", false, true)).toBe("noResult");
    expect(statusBucket("TIMEOUT", false, true)).toBe("failed");
    expect(statusBucket("PASSED", true, true)).toBe("cached");
    expect(statusBucket("PASSED", false, true)).toBe("passed");
    expect(statusBucket("FLAKY", false, true)).toBe("flaky");
  });
});

describe("binConcurrency", () => {
  it("counts running and completed per bin", () => {
    const rows = [
      { start: 0, stop: 30000, cached: false },
      { start: 10000, stop: 20000, cached: false },
      { start: null, stop: null, cached: true },
    ];
    const bins = binConcurrency(rows, 0, 10);
    expect(bins.slice(0, 3).map((b) => b.running)).toEqual([1, 2, 1]);
    expect(bins[0].completed).toBe(1);
    expect(bins[0].t).toBe(0);
    expect(bins[2].completed).toBe(2);
  });
});

describe("binConcurrency live rows", () => {
  it("keeps a start-only row running and never completed", () => {
    const bins = binConcurrency(
      [
        { start: 10000, stop: null, cached: false },
        { start: 0, stop: 30000, cached: false },
      ],
      0,
      10,
    );
    expect(bins.map((b) => b.running)).toEqual([1, 2, 2, 1]);
    expect(bins.map((b) => b.completed)).toEqual([0, 0, 0, 1]);
  });
  it("counts a stop-only row as completed only", () => {
    const bins = binConcurrency(
      [{ start: null, stop: 20000, cached: false }],
      0,
      10,
    );
    expect(bins.map((b) => b.running)).toEqual([0, 0, 0]);
    expect(bins.map((b) => b.completed)).toEqual([0, 0, 1]);
  });
  it("guards invalid bin sizes", () => {
    expect(binConcurrency([], 0, 0)).toEqual([]);
    expect(binConcurrency([], 0, Number.NaN)).toEqual([]);
  });
});

describe("extractTimingBreakdown", () => {
  const tb = {
    Name: "totalTime",
    DurationMillis: 200000,
    Children: [
      { Name: "queueTime", DurationMillis: 1678, Children: [] },
      { Name: "executionWallTime", DurationMillis: 194574, Children: [] },
      { Name: "mystery", DurationMillis: 9, Children: [] },
    ],
  };
  it("extracts known children", () => {
    expect(extractTimingBreakdown(tb)).toEqual({
      queue: 1678,
      fetch: 0,
      setup: 0,
      execution: 194574,
      processOutputs: 0,
      upload: 0,
      network: 0,
    });
  });
  it("accepts JSON strings", () => {
    expect(extractTimingBreakdown(JSON.stringify(tb))?.queue).toBe(1678);
  });
  it("returns null for non-objects", () => {
    expect(extractTimingBreakdown(null)).toBeNull();
    expect(extractTimingBreakdown("nope")).toBeNull();
    expect(extractTimingBreakdown(5)).toBeNull();
  });
});

describe("formatDelta", () => {
  it("formats", () => {
    expect(formatDelta(null)).toBe("—");
    expect(formatDelta(Number.POSITIVE_INFINITY)).toBe("—");
    expect(formatDelta(Number.NaN)).toBe("—");
    expect(formatDelta(0.34)).toBe("+34%");
    expect(formatDelta(-0.41)).toBe("-41%");
    expect(formatDelta(0.999)).toBe("+100%");
    expect(formatDelta(1.0)).toBe("2.0×");
    expect(formatDelta(10.73)).toBe("11.7×");
  });
});

describe("formatDurationMs", () => {
  it("formats", () => {
    expect(formatDurationMs(null)).toBe("—");
    expect(formatDurationMs(19)).toBe("19ms");
    expect(formatDurationMs(0)).toBe("0ms");
    expect(formatDurationMs(150)).toBe("0.1s");
    expect(formatDurationMs(9300)).toBe("9.3s");
    expect(formatDurationMs(42000)).toBe("42s");
    expect(formatDurationMs(184000)).toBe("3m 04s");
    expect(formatDurationMs(4020000)).toBe("1h 7m");
  });
});

describe("median", () => {
  it("computes", () => {
    expect(median([])).toBeNull();
    expect(median([3, 1, 2])).toBe(2);
    expect(median([1, 2, 3, 4])).toBe(2.5);
  });
});

describe("escapeHtml", () => {
  it("escapes markup", () => {
    expect(escapeHtml(`<img src=x onerror="a('b')">&`)).toBe(
      "&lt;img src=x onerror=&quot;a(&#39;b&#39;)&quot;&gt;&amp;",
    );
  });
});

describe("formatCount", () => {
  it("adds thousands separators", () => {
    expect(formatCount(2176)).toBe("2,176");
  });
});
