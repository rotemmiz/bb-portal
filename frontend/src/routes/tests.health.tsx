import { createFileRoute, Outlet } from "@tanstack/react-router";
import { healthScopeSearchSchema } from "@/components/TestHealth";
import { env } from "@/utils/env";
import { requireFeature } from "@/utils/featureGuard";

// Nested under /tests, so it also needs the tests page (bes.pageTests).
export const Route = createFileRoute("/tests/health")({
  component: Outlet,
  validateSearch: (search) => healthScopeSearchSchema.parse(search),
  beforeLoad: requireFeature(env.featureFlags?.bes?.pageTestHealth),
});
