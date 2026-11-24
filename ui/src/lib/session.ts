import { createContext, useContext } from "react";
import type { Org, User } from "../api";

export interface Session {
  user: User;
  /** Personal org first, then by name. */
  orgs: Org[];
  reloadOrgs: () => Promise<void>;
}

export const SessionContext = createContext<Session | null>(null);

export function useSession(): Session {
  const session = useContext(SessionContext);
  if (!session) throw new Error("useSession must be used inside the app shell");
  return session;
}

export function sortOrgs(orgs: Org[]): Org[] {
  return [...orgs].sort((a, b) => {
    if (Boolean(a.personal) !== Boolean(b.personal)) return a.personal ? -1 : 1;
    return (a.name || a.slug || "").localeCompare(b.name || b.slug || "");
  });
}

const LAST_ORG_KEY = "reagent.lastOrg";

export function rememberOrg(slug: string): void {
  try {
    window.localStorage.setItem(LAST_ORG_KEY, slug);
  } catch {
    // Storage can be unavailable (private mode); the org switcher still works without it.
  }
}

/** The org to use on pages whose URL does not name one. */
export function preferredOrg(orgs: Org[]): Org | undefined {
  let last: string | null = null;
  try {
    last = window.localStorage.getItem(LAST_ORG_KEY);
  } catch {
    last = null;
  }
  return orgs.find((o) => o.slug === last) ?? orgs[0];
}

export const ROLE_LABELS: Record<string, string> = {
  ROLE_OWNER: "Owner",
  ROLE_ADMIN: "Admin",
  ROLE_MEMBER: "Member",
};

export function roleLabel(role: string | undefined): string {
  return (role && ROLE_LABELS[role]) || "Unknown";
}
