import { Navigate } from "react-router-dom";
import { api } from "../api";
import { Loading } from "../components/ui";
import { useSession } from "../lib/session";
import { useLoad } from "../lib/useLoad";

/**
 * Sends the user to their first organization: the personal one, when it exists.
 * An organization that has never had a review opens on the setup steps, any
 * other on its runs.
 */
export function Home() {
  const { orgs } = useSession();
  const first = orgs[0]?.slug;
  const runs = useLoad(`home:${first ?? ""}`, async () => (first ? api.listRuns(first) : []));
  if (!first) return <Navigate to="/orgs/new" replace />;
  if (runs.loading) return <Loading />;
  // When the runs cannot be loaded, the Runs page is the one that says why.
  const page = runs.data && runs.data.length === 0 ? "setup" : "runs";
  return <Navigate to={`/orgs/${encodeURIComponent(first)}/${page}`} replace />;
}
