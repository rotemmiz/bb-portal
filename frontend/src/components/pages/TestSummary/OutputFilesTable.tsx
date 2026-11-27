import { Table } from "antd";
import type React from "react";
import { useMemo } from "react";
import { cacheLocationFromBooleans } from "@/components/CacheLocationTag";
import { getFragmentData } from "@/graphql/__generated__";
import type { InvocationTestResultDetailsFragment } from "@/graphql/__generated__/graphql";
import { FILE_DETAILS_FRAGMENT } from "@/types/GraphqlFileFragment";
import {
  type TestSummaryDetailsTableRows,
  testActionOutputColumns,
  testResultColumns,
} from "./columns";

interface Props {
  testResults: readonly InvocationTestResultDetailsFragment[];
}

/** The output files of every attempt, grouped by attempt. */
export const OutputFilesTable: React.FC<Props> = ({ testResults }) => {
  const tableRows: TestSummaryDetailsTableRows[] = useMemo(
    () =>
      testResults.flatMap(
        (tr) =>
          tr.testActionOutput?.map((file, index) => ({
            isFirstTestResultRow: index === 0,
            numberOfTestResultRows: tr.testActionOutput?.length ?? 0,
            id: tr.id,
            run: tr.run,
            shard: tr.shard,
            attempt: tr.attempt,
            status: tr.status ?? undefined,
            exitCode: tr.exitCode ?? undefined,
            strategy: tr.strategy ?? undefined,
            cacheLocation: cacheLocationFromBooleans(
              tr.cachedLocally,
              tr.cachedRemotely,
            ),
            testAttemptDurationInMs: tr.testAttemptDurationInMs ?? undefined,
            file: getFragmentData(FILE_DETAILS_FRAGMENT, file),
          })) ?? [],
      ),
    [testResults],
  );

  return (
    <Table
      columns={[...testResultColumns, ...testActionOutputColumns]}
      bordered={true}
      style={{ width: "100%" }}
      scroll={{ x: "max-content" }}
      dataSource={tableRows}
      rowKey={(r) => `${r.id}/${r.file.id}`}
      size="small"
      pagination={false}
    />
  );
};
