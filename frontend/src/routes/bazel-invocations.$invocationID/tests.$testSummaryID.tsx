import { createFileRoute } from "@tanstack/react-router";
import { TestSummaryPage } from "@/components/pages/TestSummary";
import { NotFoundError } from "@/main";
import { env } from "@/utils/env";
import { requireFeature } from "@/utils/featureGuard";
import { generatePageTitle } from "@/utils/generatePageTitle";

export const Route = createFileRoute(
  "/bazel-invocations/$invocationID/tests/$testSummaryID",
)({
  component: RouteComponent,
  beforeLoad: requireFeature(env.featureFlags?.bes?.pageTests),
  head: (_ctx) => ({
    meta: [
      {
        title: generatePageTitle([
          "Invocation",
          "Tests",
          _ctx.params.testSummaryID,
          _ctx.params.invocationID,
        ]),
      },
    ],
  }),
});

function throwNotFound(details?: string): never {
  throw new NotFoundError("test summary", details);
}

function RouteComponent() {
  const { invocationID, testSummaryID } = Route.useParams();
  return (
    <TestSummaryPage
      invocationId={invocationID}
      testSummaryId={testSummaryID}
      onNotFound={throwNotFound}
    />
  );
}
