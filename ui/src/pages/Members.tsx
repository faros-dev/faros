import { useState, type FormEvent } from "react";
import { api, type Member, type Role } from "../api";
import { errorMessage } from "../api/client";
import { Avatar, ConfirmButton, ErrorBanner, Loading, PageHeader } from "../components/ui";
import { useTableFilter } from "../components/filter";
import { roleLabel, useSession } from "../lib/session";
import { formatDate } from "../lib/time";
import { useLoad } from "../lib/useLoad";
import { useOrg } from "../lib/useOrg";

const ROLES: Role[] = ["ROLE_MEMBER", "ROLE_ADMIN", "ROLE_OWNER"];

function AddMemberForm({ org, onAdded }: { org: string; onAdded: () => Promise<void> }) {
  const [login, setLogin] = useState("");
  const [role, setRole] = useState<Role>("ROLE_MEMBER");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();

  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError(undefined);
    try {
      await api.addMember(org, login.trim(), role);
      setLogin("");
      setRole("ROLE_MEMBER");
      await onAdded();
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <form className="panel form" onSubmit={submit} aria-label="Add member">
      <h2>Add member</h2>
      {error && <ErrorBanner message={error} />}
      <div className="form-row">
        <label className="field">
          <span className="field-label">Login</span>
          <input
            value={login}
            onChange={(e) => setLogin(e.target.value)}
            placeholder="octocat"
            autoCapitalize="none"
            spellCheck={false}
            required
          />
        </label>
        <label className="field field-narrow">
          <span className="field-label">Role</span>
          <select value={role} onChange={(e) => setRole(e.target.value as Role)}>
            {ROLES.map((r) => (
              <option key={r} value={r}>
                {roleLabel(r)}
              </option>
            ))}
          </select>
        </label>
        <button type="submit" className="btn btn-primary" disabled={busy || !login.trim()}>
          {busy ? "Adding…" : "Add member"}
        </button>
      </div>
      <span className="field-hint">The person must have signed in to this instance at least once.</span>
    </form>
  );
}

export function Members() {
  const org = useOrg();
  const { user, reloadOrgs } = useSession();
  const canManage = org.role === "ROLE_OWNER";
  const members = useLoad(`members:${org.slug}`, () => api.listMembers(org.slug));
  const [actionError, setActionError] = useState<string>();
  const [busyId, setBusyId] = useState<string>();

  async function changeRole(m: Member, role: Role) {
    const id = m.user?.id;
    if (!id) return;
    setBusyId(id);
    setActionError(undefined);
    try {
      await api.updateMember(org.slug, id, role);
      await members.reload();
      if (id === user.id) await reloadOrgs();
    } catch (err) {
      setActionError(`Could not change the role of ${m.user?.login}: ${errorMessage(err)}`);
    } finally {
      setBusyId(undefined);
    }
  }

  async function remove(m: Member) {
    const id = m.user?.id;
    if (!id) return;
    setActionError(undefined);
    try {
      await api.removeMember(org.slug, id);
      if (id === user.id) {
        // Removed ourselves: this org is gone from our list.
        window.location.assign("/");
        return;
      }
      await members.reload();
    } catch (err) {
      setActionError(`Could not remove ${m.user?.login}: ${errorMessage(err)}`);
    }
  }

  const list = members.data ?? [];
  const filter = useTableFilter(list, {
    noun: "members",
    text: (m) => [m.user?.login, m.user?.name],
    facets: [
      {
        key: "role",
        label: "Role",
        options: ROLES.map((r) => ({ value: r, label: roleLabel(r), test: (m) => m.role === r })),
      },
    ],
  });

  return (
    <>
      <PageHeader
        title="Members"
        description={
          canManage
            ? "People who can see this organization's runs and configuration."
            : "People in this organization. Only owners can add or change members."
        }
      />

      {actionError && <ErrorBanner message={actionError} />}
      {canManage && <AddMemberForm org={org.slug} onAdded={members.reload} />}

      {members.loading ? (
        <Loading label="Loading members" />
      ) : members.error && !members.data ? (
        <ErrorBanner message={members.error} onRetry={() => void members.reload()} />
      ) : (
        <>
          {filter.bar}
          {filter.rows.length === 0 ? (
            filter.none
          ) : (
            <div className="table-wrap">
              <table>
                <thead>
                  <tr>
                    <th scope="col">Member</th>
                    <th scope="col">Role</th>
                    <th scope="col">Joined</th>
                    {canManage && (
                      <th scope="col">
                        <span className="visually-hidden">Actions</span>
                      </th>
                    )}
                  </tr>
                </thead>
                <tbody>
                  {filter.rows.map((m) => (
                    <tr key={m.user?.id}>
                      <th scope="row">
                        <span className="member">
                          <Avatar url={m.user?.avatarUrl} login={m.user?.login} />
                          <span>
                            {m.user?.login}
                            {m.user?.id === user.id && <span className="muted"> (you)</span>}
                            {m.user?.name && <span className="member-name muted">{m.user.name}</span>}
                          </span>
                        </span>
                      </th>
                      <td>
                        {canManage ? (
                          <select
                            aria-label={`Role of ${m.user?.login}`}
                            value={m.role}
                            disabled={busyId === m.user?.id}
                            onChange={(e) => void changeRole(m, e.target.value as Role)}
                          >
                            {ROLES.map((r) => (
                              <option key={r} value={r}>
                                {roleLabel(r)}
                              </option>
                            ))}
                          </select>
                        ) : (
                          roleLabel(m.role)
                        )}
                      </td>
                      <td>{formatDate(m.joinedAt)}</td>
                      {canManage && (
                        <td className="row-actions">
                          <ConfirmButton
                            label={m.user?.id === user.id ? "Leave" : "Remove"}
                            confirmLabel={m.user?.id === user.id ? "Leave organization" : `Remove ${m.user?.login}`}
                            onConfirm={() => remove(m)}
                          />
                        </td>
                      )}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </>
      )}
    </>
  );
}
