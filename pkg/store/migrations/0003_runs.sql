-- One review of one pull request at one commit. The table doubles as the job
-- queue: the dispatcher claims rows with status 'queued'.
CREATE TABLE runs (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id        uuid NOT NULL REFERENCES orgs(id) ON DELETE CASCADE,
    repository_id uuid NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    pr_number     integer NOT NULL,
    pr_title      text NOT NULL DEFAULT '',
    pr_url        text NOT NULL DEFAULT '',
    head_sha      text NOT NULL,
    base_sha      text NOT NULL,
    head_ref      text NOT NULL DEFAULT '',
    base_ref      text NOT NULL DEFAULT '',
    trigger       text NOT NULL CHECK (trigger IN ('webhook', 'manual', 'retry')),
    status        text NOT NULL DEFAULT 'queued'
                  CHECK (status IN ('queued', 'running', 'succeeded', 'failed', 'cancelled', 'superseded')),
    status_detail text NOT NULL DEFAULT '',
    harness       text NOT NULL,
    -- The prompt as it was when the run was queued, so a run can be explained later.
    prompt        text NOT NULL,
    runner_id     uuid REFERENCES runners(id) ON DELETE SET NULL,
    -- Kept separately so the name survives the runner being deleted.
    runner_name   text NOT NULL DEFAULT '',
    attempts      integer NOT NULL DEFAULT 0,
    summary       text NOT NULL DEFAULT '',
    review_url    text NOT NULL DEFAULT '',
    check_run_id  text NOT NULL DEFAULT '',
    created_at    timestamptz NOT NULL DEFAULT now(),
    started_at    timestamptz,
    finished_at   timestamptz
);
CREATE INDEX runs_org_created ON runs(org_id, created_at DESC);
CREATE INDEX runs_active ON runs(created_at) WHERE status IN ('queued', 'running');
CREATE INDEX runs_pull_request ON runs(repository_id, pr_number);

CREATE TABLE run_log (
    run_id     uuid NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
    seq        bigint NOT NULL,
    kind       text NOT NULL,
    text       text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (run_id, seq)
);

CREATE TABLE findings (
    run_id     uuid NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
    idx        integer NOT NULL,
    path       text NOT NULL,
    start_line integer NOT NULL,
    end_line   integer NOT NULL,
    severity   text NOT NULL CHECK (severity IN ('info', 'warning', 'error')),
    body       text NOT NULL,
    suggestion text NOT NULL DEFAULT '',
    -- Whether it was posted as a comment on the line, or listed in the summary
    -- because the line is not part of the pull request's diff.
    inline     boolean NOT NULL DEFAULT false,
    PRIMARY KEY (run_id, idx)
);
