import type React from "react";
import { useMemo } from "react";
import { STATUS_COLORS } from "@/components/TestInsights/constants";
import { formatDurationMs } from "@/components/TestInsights/insights";
import { type Attempt, FAILING_STATUSES } from "./detail";
import styles from "./TestSummary.module.css";

const statusColor = (status: string): string => {
  if (status === "PASSED") return STATUS_COLORS.PASSED;
  if (status === "FLAKY") return STATUS_COLORS.FLAKY;
  if (FAILING_STATUSES.has(status)) return STATUS_COLORS.FAILED;
  return STATUS_COLORS.NO_RESULT;
};

interface Props {
  attempts: Attempt[];
  runs: number;
  selectedId: string | undefined;
  onSelect: (id: string) => void;
}

/** One tile per shard listing its attempts; an attempt selects its log. */
export const ShardTiles: React.FC<Props> = ({
  attempts,
  runs,
  selectedId,
  onSelect,
}) => {
  const shards = useMemo(() => {
    const byShard = new Map<number, Attempt[]>();
    for (const a of attempts) {
      const list = byShard.get(a.shard);
      if (list) list.push(a);
      else byShard.set(a.shard, [a]);
    }
    return [...byShard.entries()];
  }, [attempts]);

  return (
    <div className={styles.shards}>
      {shards.map(([shard, list]) => (
        <div key={shard} className={styles.shard}>
          <div className={styles.shardTitle}>
            {shards.length > 1 ? `Shard ${shard}` : "Attempts"}
          </div>
          {list.map((a) => {
            const color = statusColor(a.status);
            const selected = a.id === selectedId;
            const passed = a.status === "PASSED";
            return (
              <button
                key={a.id}
                type="button"
                data-attempt={a.id}
                aria-pressed={selected}
                className={`${styles.attempt} ${selected ? styles.attemptSelected : ""}`}
                style={{ background: `${color}1f` }}
                title={`Show the log of ${runs > 1 ? `run ${a.run} ` : ""}attempt ${a.attempt}`}
                onClick={() => onSelect(a.id)}
              >
                <span>
                  {runs > 1 ? `r${a.run} ` : ""}#{a.attempt}{" "}
                  {passed ? "✓" : `✕ ${a.status || "no result"}`}
                </span>
                <b>{formatDurationMs(a.durationMs)}</b>
              </button>
            );
          })}
        </div>
      ))}
    </div>
  );
};
