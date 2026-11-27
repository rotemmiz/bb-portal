import { SearchOutlined } from "@ant-design/icons";
import { Link } from "@tanstack/react-router";
import type { FilterValue } from "antd/es/table/interface";
import { SearchFilterIcon, SearchWidget } from "@/components/SearchWidgets";
import { type Baseline, baselineOf } from "@/components/TestDashboard/summary";
import { STATUS_COLORS } from "@/components/TestInsights/constants";
import {
  classify,
  deltaRatio,
  formatDelta,
  formatDurationMs,
} from "@/components/TestInsights/insights";
import { RunStatus } from "@/components/TestInsights/RunStatus";
import {
  OrderDirection,
  type TestSummaryNodeFragment,
  type TestSummaryOrder,
  TestSummaryOrderField,
  type TestSummaryWhereInput,
} from "@/graphql/__generated__/graphql";
import type { TableColumnTypeWithFilter } from "@/types/TableColumnTypeWithFilter";
import { TEST_STATUS_FILTERS } from "@/types/TestStatus";
import { readableDurationFromMilliseconds } from "@/utils/time";
import styles from "../../theme/theme.module.css";
import { CacheLocation, CacheLocationTag } from "../CacheLocationTag";

export type TestTabRowType = TestSummaryNodeFragment & {
  cacheLocation: CacheLocation;
};

export const defaultSorting: TestSummaryOrder = {
  field: TestSummaryOrderField.TotalRunDurationInMs,
  direction: OrderDirection.Desc,
};

/** Baselines keyed by test summary ID. */
export type TestBaselines = Map<string, Baseline>;

function comparison(record: TestTabRowType, baselines?: TestBaselines) {
  const baseline = baselines?.get(record.id);
  const duration = record.totalRunDurationInMs ?? null;
  const cached =
    record.cacheLocation === CacheLocation.Remote ||
    record.cacheLocation === CacheLocation.Local;
  const change = classify(duration, baselineOf(baseline), cached);
  if (change === "none") return null;
  return {
    change,
    medianMs: baseline?.medianMs ?? null,
    delta: deltaRatio(duration, baseline?.medianMs ?? null),
  };
}

/**
 * `live` is whether the invocation is still running: a test without a
 * status is running then, and has no result otherwise, as on the dashboard.
 */
export const getColumns = (
  invocationID: string,
  baselines?: TestBaselines,
  live = false,
): TableColumnTypeWithFilter<TestTabRowType, TestSummaryWhereInput>[] => {
  return [
    {
      key: "overallStatus",
      title: "Status",
      render: (_, record) => (
        <RunStatus status={record.overallStatus} inProgress={live} />
      ),
      width: 200,
      filters: TEST_STATUS_FILTERS,
      applyFilter: (value: FilterValue) => {
        if (!value || value.length === 0) {
          return undefined;
        }
        return [
          {
            overallStatusIn: value as TestSummaryWhereInput["overallStatusIn"],
          },
        ];
      },
    },
    {
      key: "cacheLocation",
      title: "Cache Location",
      render: (_, record) => (
        <CacheLocationTag cacheLocation={record.cacheLocation} />
      ),
      width: 130,
    },
    {
      key: "totalRunDurationInMs",
      title: "Duration",
      render: (_, record) => (
        <span className={styles.numberFormat}>
          {readableDurationFromMilliseconds(record.totalRunDurationInMs, {
            smallestUnit: "ms",
          })}
        </span>
      ),
      width: 120,
      sortDirections: ["ascend", "descend", "ascend"],
      defaultSortOrder:
        defaultSorting.direction === OrderDirection.Asc ? "ascend" : "descend",
      // Using a dummy sorter function as sorting is handled server-side
      sorter: (_a, _b) => 0,
    },
    {
      key: "usual",
      title: "Usual",
      render: (_, record) => {
        const c = comparison(record, baselines);
        return (
          <span className={styles.numberFormat}>
            {c ? formatDurationMs(c.medianMs) : "—"}
          </span>
        );
      },
      width: 100,
    },
    {
      key: "delta",
      title: "Δ",
      render: (_, record) => {
        const c = comparison(record, baselines);
        if (!c) return "—";
        const color =
          c.change === "slower"
            ? STATUS_COLORS.FAILED
            : c.change === "faster"
              ? STATUS_COLORS.PASSED
              : undefined;
        return (
          <span className={styles.numberFormat} style={{ color }}>
            {formatDelta(c.delta)}
          </span>
        );
      },
      width: 90,
    },
    {
      key: "label",
      title: "Label",
      render: (_, record) => (
        <Link
          to="/bazel-invocations/$invocationID/tests/$testSummaryID"
          params={{ invocationID: invocationID, testSummaryID: record.id }}
        >
          {record.invocationTarget.target.label}
        </Link>
      ),
      ellipsis: true,
      filterSearch: true,
      filterDropdown: (filterProps) => (
        <SearchWidget placeholder="Target Pattern..." {...filterProps} />
      ),
      filterIcon: (filtered) => (
        <SearchFilterIcon icon={<SearchOutlined />} filtered={filtered} />
      ),
      applyFilter: (value: FilterValue) => {
        if (!value || value.length === 0) {
          return undefined;
        }
        return [
          {
            hasInvocationTargetWith: [
              {
                hasTargetWith: [
                  {
                    labelContainsFold: value[0] as string,
                  },
                ],
              },
            ],
          },
        ];
      },
    },
  ];
};
