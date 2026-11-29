import { createFileRoute } from "@tanstack/react-router";
import { Empty } from "antd";
import { targetSearchSchema } from "@/components/TestHealth/common";
import { TargetHealthPage } from "@/components/TestHealth/TargetHealthPage";
import { generatePageTitle } from "@/utils/generatePageTitle";

// The label is a search param, e.g. ?label=%2F%2Fapp%2Ffoo%3Afoo_test: in
// the path, HTTP servers would decode and clean its slashes before routing.
export const Route = createFileRoute("/tests/health/target")({
  component: RouteComponent,
  validateSearch: (search) => targetSearchSchema.parse(search),
  head: (ctx) => ({
    meta: [
      {
        title: generatePageTitle([ctx.match.search.label, "Test health"]),
      },
    ],
  }),
});

function RouteComponent() {
  const { label, source, windowDays } = Route.useSearch();
  if (!label) {
    return <Empty description="No test given: open a test from Test health" />;
  }
  return (
    <TargetHealthPage label={label} source={source} windowDays={windowDays} />
  );
}
