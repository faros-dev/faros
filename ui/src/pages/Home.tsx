import { Navigate } from "react-router-dom";
import { useSession } from "../lib/session";

/** Sends the user to their first organization: the personal one, when it exists. */
export function Home() {
  const { orgs } = useSession();
  const first = orgs[0]?.slug;
  return <Navigate to={first ? `/orgs/${encodeURIComponent(first)}/runs` : "/orgs/new"} replace />;
}
