-- Row-level security: the database itself keeps organizations apart, as a
-- second barrier behind the org_id in every query. See pkg/store/scope.go for
-- how a connection is scoped.
--
-- Policies do not bind the owner of a table or a superuser, and the server
-- connects as one of those. Requests on behalf of an organization therefore
-- run as reagent_tenant, a role that cannot log in and owns nothing.
--
-- Roles belong to the whole database server, not to this database. Creating
-- one needs CREATEROLE; without it, a database administrator creates the role
-- once and grants it to the server's user.
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'reagent_tenant') THEN
        BEGIN
            CREATE ROLE reagent_tenant NOLOGIN;
        EXCEPTION
            -- Another database on this server created it at the same moment.
            WHEN duplicate_object OR unique_violation THEN NULL;
            WHEN insufficient_privilege THEN
                RAISE EXCEPTION 'database user % may not create roles. As a database administrator run: CREATE ROLE reagent_tenant NOLOGIN; GRANT reagent_tenant TO %; then start reagent again',
                    current_user, current_user;
        END;
    END IF;
    -- Lets the server's user switch to the role. Not possible when someone
    -- else created the role; the server checks after migrating and says so.
    BEGIN
        EXECUTE format('GRANT reagent_tenant TO %I', current_user);
    EXCEPTION WHEN insufficient_privilege THEN NULL;
    END;

    EXECUTE format('GRANT USAGE ON SCHEMA %I TO reagent_tenant', current_schema());
    EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA %I TO reagent_tenant', current_schema());
    -- Tables added by later migrations. They still need a policy of their
    -- own; a test fails when a table with an org_id has none.
    EXECUTE format('ALTER DEFAULT PRIVILEGES IN SCHEMA %I GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO reagent_tenant', current_schema());
END $$;
REVOKE ALL ON schema_migrations FROM reagent_tenant;

-- The organization the connection is scoped to, or NULL for none. Policies
-- call it through a sub-select so it is evaluated once per query, not per row.
CREATE FUNCTION reagent_current_org() RETURNS uuid LANGUAGE sql STABLE
AS $$ SELECT nullif(current_setting('reagent.org_id', true), '')::uuid $$;

-- Tables whose rows belong to exactly one organization. One policy covers
-- reading and writing: a row can be seen, changed, or created only for the
-- organization in scope.
ALTER TABLE runners ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant ON runners USING (org_id = (SELECT reagent_current_org()));
ALTER TABLE installations ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant ON installations USING (org_id = (SELECT reagent_current_org()));
ALTER TABLE repositories ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant ON repositories USING (org_id = (SELECT reagent_current_org()));
ALTER TABLE connection_setups ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant ON connection_setups USING (org_id = (SELECT reagent_current_org()));
ALTER TABLE runs ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant ON runs USING (org_id = (SELECT reagent_current_org()));
ALTER TABLE prompts ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant ON prompts USING (org_id = (SELECT reagent_current_org()));
ALTER TABLE skills ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant ON skills USING (org_id = (SELECT reagent_current_org()));
ALTER TABLE rules ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant ON rules USING (org_id = (SELECT reagent_current_org()));
ALTER TABLE model_credentials ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant ON model_credentials USING (org_id = (SELECT reagent_current_org()));
-- Deliveries that could not be tied to an organization have no org_id and are
-- visible to none.
ALTER TABLE webhook_deliveries ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant ON webhook_deliveries USING (org_id = (SELECT reagent_current_org()));

-- Tables that hang off one of the above and carry no org_id of their own.
-- The sub-select is itself subject to the parent's policy.
ALTER TABLE run_log ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant ON run_log USING (EXISTS (SELECT 1 FROM runs r WHERE r.id = run_log.run_id));
ALTER TABLE findings ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant ON findings USING (EXISTS (SELECT 1 FROM runs r WHERE r.id = findings.run_id));
ALTER TABLE prompt_versions ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant ON prompt_versions USING (EXISTS (SELECT 1 FROM prompts p WHERE p.id = prompt_versions.prompt_id));
ALTER TABLE rule_skills ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant ON rule_skills USING (EXISTS (SELECT 1 FROM rules r WHERE r.id = rule_skills.rule_id));

-- Connections: every organization may read the one shared by the instance
-- (org_id IS NULL), because its installations are made with it. Only the
-- system scope may create or change it.
ALTER TABLE code_provider_connections ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_read ON code_provider_connections FOR SELECT
    USING (org_id IS NULL OR org_id = (SELECT reagent_current_org()));
CREATE POLICY tenant_insert ON code_provider_connections FOR INSERT
    WITH CHECK (org_id = (SELECT reagent_current_org()));
CREATE POLICY tenant_update ON code_provider_connections FOR UPDATE
    USING (org_id = (SELECT reagent_current_org()));
CREATE POLICY tenant_delete ON code_provider_connections FOR DELETE
    USING (org_id = (SELECT reagent_current_org()));

-- Not covered, deliberately: users, identities, sessions, api_tokens and
-- cli_logins belong to people, not organizations; orgs and memberships are
-- what a request is checked against before it has a scope.
