import type React from "react";
import { STATUS_COLORS } from "@/components/TestInsights/constants";

const WIDTH = 120;
const HEIGHT = 24;
const PREVIOUS_PASSED_COLOR = "#c4cbd3";

function previousColor(status: string): string {
  switch (status) {
    case "PASSED":
      return PREVIOUS_PASSED_COLOR;
    case "FLAKY":
      return STATUS_COLORS.FLAKY;
    default:
      return STATUS_COLORS.FAILED;
  }
}

interface Props {
  /** Earlier runs, oldest first. */
  recent: { durationMs: number; status: string }[];
  /** This run's duration, drawn last and highlighted. */
  current: number | null;
  /** Accessible name of the chart. */
  label?: string;
}

/** Bars for the last runs of a test followed by this run. */
export const Sparkline: React.FC<Props> = ({
  recent,
  current,
  label = "Durations of the last runs and this run",
}) => {
  const bars = recent.map((r) => ({
    value: r.durationMs,
    color: previousColor(r.status),
  }));
  if (current !== null) {
    bars.push({ value: current, color: STATUS_COLORS.RUNNING });
  }
  if (bars.length === 0) return null;
  const max = Math.max(1, ...bars.map((b) => b.value));
  const barWidth = WIDTH / Math.max(bars.length, 8);
  return (
    <svg width={WIDTH} height={HEIGHT} role="img" aria-label={label}>
      {bars.map((b, i) => {
        const h = Math.max(2, (b.value / max) * HEIGHT);
        return (
          <rect
            // biome-ignore lint/suspicious/noArrayIndexKey: positional bars
            key={i}
            x={i * barWidth + 1}
            y={HEIGHT - h}
            width={Math.max(1, barWidth - 2)}
            height={h}
            rx={1.5}
            fill={b.color}
          />
        );
      })}
    </svg>
  );
};
