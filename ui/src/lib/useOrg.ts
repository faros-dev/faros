import { useParams } from "react-router-dom";
import type { Org } from "../api";
import { useSession } from "./session";

/** The organization named in the URL. The app shell only renders org pages when it exists. */
export function useOrg(): Org & { slug: string } {
  const { org: slug } = useParams();
  const { orgs } = useSession();
  const org = orgs.find((o) => o.slug === slug);
  if (!org || !org.slug) throw new Error("useOrg must be used on a route under /orgs/:org");
  return org as Org & { slug: string };
}
