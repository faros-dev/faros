import { useState, type FormEvent } from "react";
import { useNavigate } from "react-router-dom";
import { api } from "../api";
import { errorMessage } from "../api/client";
import { ErrorBanner, PageHeader } from "../components/ui";
import { useSession } from "../lib/session";

function slugify(value: string): string {
  return value
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 40);
}

export function NewOrg() {
  const { reloadOrgs } = useSession();
  const navigate = useNavigate();
  const [name, setName] = useState("");
  const [slug, setSlug] = useState("");
  const [slugEdited, setSlugEdited] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();

  const effectiveSlug = slugEdited ? slug : slugify(name);

  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError(undefined);
    try {
      const org = await api.createOrg(effectiveSlug, name.trim());
      await reloadOrgs();
      navigate(`/orgs/${encodeURIComponent(org.slug ?? effectiveSlug)}/runners`);
    } catch (err) {
      setError(errorMessage(err));
      setBusy(false);
    }
  }

  return (
    <>
      <PageHeader
        title="New organization"
        description="An organization owns runners, repositories and review configuration. You become its owner and can add members afterwards."
      />
      <form className="panel form" onSubmit={submit}>
        {error && <ErrorBanner message={error} />}
        <label className="field">
          <span className="field-label">Name</span>
          <input value={name} onChange={(e) => setName(e.target.value)} placeholder="Acme Platform Team" required autoFocus />
        </label>
        <label className="field">
          <span className="field-label">Slug</span>
          <input
            value={effectiveSlug}
            onChange={(e) => {
              setSlugEdited(true);
              setSlug(e.target.value);
            }}
            pattern="[a-z0-9]([a-z0-9-]*[a-z0-9])?"
            title="Lowercase letters, digits and hyphens. Must start and end with a letter or digit."
            placeholder="acme-platform"
            autoCapitalize="none"
            spellCheck={false}
            required
          />
          <span className="field-hint">Used in URLs: /orgs/{effectiveSlug || "your-slug"}. Lowercase letters, digits and hyphens.</span>
        </label>
        <div className="form-actions">
          <button type="submit" className="btn btn-primary" disabled={busy || !name.trim() || !effectiveSlug}>
            {busy ? "Creating…" : "Create organization"}
          </button>
          <button type="button" className="btn" onClick={() => navigate(-1)} disabled={busy}>
            Cancel
          </button>
        </div>
      </form>
    </>
  );
}
