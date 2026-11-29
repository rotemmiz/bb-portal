import { createFileRoute } from "@tanstack/react-router";
import {
  TestHealthPage,
  type TestHealthSearch,
  testHealthOverviewSearchSchema,
} from "@/components/TestHealth";
import { generatePageTitle } from "@/utils/generatePageTitle";

export const Route = createFileRoute("/tests/health/")({
  component: RouteComponent,
  validateSearch: (search) => testHealthOverviewSearchSchema.parse(search),
  head: (_ctx) => ({ meta: [{ title: generatePageTitle(["Test health"]) }] }),
});

function RouteComponent() {
  const search = Route.useSearch();
  const navigate = Route.useNavigate();
  const onSearchChange = (patch: Partial<TestHealthSearch>) =>
    navigate({ search: (prev) => ({ ...prev, ...patch }) });
  return <TestHealthPage search={search} onSearchChange={onSearchChange} />;
}
