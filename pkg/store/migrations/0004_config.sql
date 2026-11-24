-- Review instructions written by an org. The current text lives here; every
-- saved text is also kept in prompt_versions.
CREATE TABLE prompts (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id       uuid NOT NULL REFERENCES orgs(id) ON DELETE CASCADE,
    name         text NOT NULL,
    instructions text NOT NULL,
    version      integer NOT NULL DEFAULT 1,
    updated_by   uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (org_id, name)
);

CREATE TABLE prompt_versions (
    prompt_id    uuid NOT NULL REFERENCES prompts(id) ON DELETE CASCADE,
    version      integer NOT NULL,
    instructions text NOT NULL,
    created_by   uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (prompt_id, version)
);

-- Reference material for the harness. files is [{"path": ..., "content": ...}].
CREATE TABLE skills (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id      uuid NOT NULL REFERENCES orgs(id) ON DELETE CASCADE,
    name        text NOT NULL,
    description text NOT NULL DEFAULT '',
    files       jsonb NOT NULL DEFAULT '[]',
    version     integer NOT NULL DEFAULT 1,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (org_id, name)
);

-- Rules are tried in position order; the first enabled match decides.
CREATE TABLE rules (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id        uuid NOT NULL REFERENCES orgs(id) ON DELETE CASCADE,
    name          text NOT NULL,
    enabled       boolean NOT NULL DEFAULT true,
    position      integer NOT NULL,
    repositories  text[] NOT NULL DEFAULT '{}',
    base_branches text[] NOT NULL DEFAULT '{}',
    paths         text[] NOT NULL DEFAULT '{}',
    skip          boolean NOT NULL DEFAULT false,
    -- NULL means the built-in instructions, also after the prompt is deleted.
    prompt_id     uuid REFERENCES prompts(id) ON DELETE SET NULL,
    review_drafts boolean NOT NULL DEFAULT false,
    runner_labels text[] NOT NULL DEFAULT '{}',
    harness       text NOT NULL DEFAULT '',
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (org_id, name)
);
CREATE INDEX rules_org_position ON rules(org_id, position);

CREATE TABLE rule_skills (
    rule_id  uuid NOT NULL REFERENCES rules(id) ON DELETE CASCADE,
    skill_id uuid NOT NULL REFERENCES skills(id) ON DELETE CASCADE,
    PRIMARY KEY (rule_id, skill_id)
);

-- What a run was configured with when it was queued. Later edits to rules,
-- prompts or skills do not change a run.
ALTER TABLE runs
    ADD COLUMN rule_name      text NOT NULL DEFAULT '',
    ADD COLUMN prompt_name    text NOT NULL DEFAULT '',
    ADD COLUMN prompt_version integer NOT NULL DEFAULT 0,
    ADD COLUMN skill_names    text[] NOT NULL DEFAULT '{}',
    ADD COLUMN runner_labels  text[] NOT NULL DEFAULT '{}',
    ADD COLUMN skills         jsonb NOT NULL DEFAULT '[]';
