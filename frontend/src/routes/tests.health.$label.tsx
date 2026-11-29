import { createFileRoute } from "@tanstack/react-router";
import { labelFromParam } from "@/components/TestHealth/common";
import { TargetHealthPage } from "@/components/TestHealth/TargetHealthPage";
import { generatePageTitle } from "@/utils/generatePageTitle";

// The label is one path segment, encoded by labelParam.
export const Route = createFileRoute("/tests/health/$label")({
  component: RouteComponent,
  head: (ctx) => ({
    meta: [
      {
        title: generatePageTitle([
          labelFromParam(ctx.params.label),
          "Test health",
        ]),
      },
    ],
  }),
});

function RouteComponent() {
  const label = labelFromParam(Route.useParams().label);
  const { source, windowDays } = Route.useSearch();
  return (
    <TargetHealthPage label={label} source={source} windowDays={windowDays} />
  );
}
