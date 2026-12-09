# Developing faros

How to run faros on your machine, find your way around the code, and get a
change through CI. For what faros is and how to use it, see
[README.md](README.md); for why it is built the way it is, see
[DESIGN.md](DESIGN.md).

## What you need

| Tool | For | Notes |
| ---- | --- | ----- |
| Go | everything | the `go` line of `go.mod` (1.26.2); a newer Go downloads that toolchain |
| Node | the web UI | 24, as CI and the release build use |
| Docker | Postgres, images, kind | or local Postgres server binaries for the tests |
| `claude` | real reviews | Claude Code, logged in, on the machine that runs the runner |
| kind, Tilt, Helm, jq | the Tilt setup only | Helm also for `make lint-chart` |

`protoc` and its plugins are not needed up front: `make proto` installs the
pinned versions into `hack/tools/`.

## Three ways to run it

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/dev-setups-dark.svg">
  <img alt="Three ways to run faros: a single binary with Postgres in Docker, Tilt on a kind cluster, or tests only" src="docs/images/dev-setups-light.svg">
</picture>

### 1. A single binary

The quickest loop. The server runs on your machine against Postgres in Docker.

```sh
make build            # the UI, then bin/faros with the UI embedded
make dev-postgres     # Postgres 17 in Docker on 127.0.0.1:5433 (container faros-postgres)
make dev-server       # http://localhost:8080 with the development login
```

Open http://localhost:8080 and sign in with any name; the development login
asks for no password. Create an organization, then a runner on **Runners**,
and start it with the command the UI shows:

```sh
bin/faros runner start --server http://localhost:8080 --token rgr_...
```

The runner reviews with the `claude` it finds on your `PATH`. Migrations run
when the server starts, so a fresh database needs nothing else.

After a Go change, stop the server and run `make dev-server` again; it
rebuilds `bin/faros`. For the UI, keep the server running and start Vite next
to it:

```sh
cd ui && npm run dev  # http://localhost:5173, hot reload, API proxied to :8080
```

To get webhooks from GitHub on this setup, create a relay channel, forward it
to the server, and start the server with its URL **before** creating the
GitHub App, because the app is created with that URL:

```sh
make dev-webhook-relay                         # writes .tilt-dev/webhook-url
npx smee-client --url "$(cat .tilt-dev/webhook-url)" \
  --target http://localhost:8080/webhooks/github
FAROS_WEBHOOK_URL="$(cat .tilt-dev/webhook-url)" make dev-server
```

Payloads pass through smee.io, a third-party service, so use test
repositories. Without webhooks, pull requests do not reach the server, but
**Review a pull request** on the Runs page and repositories added through a
GitHub user connection (which are polled) still work.

Every server flag has an environment variable (`FAROS_LISTEN`,
`FAROS_DATABASE_URL`, `FAROS_EXTERNAL_URL` and so on); `bin/faros server
--help` lists them.

### 2. Tilt on kind

The production Helm chart, end to end, with sign-in through Dex.

```sh
make tilt-up          # creates kind cluster "faros", then runs tilt up
make kind-down        # deletes the cluster
```

The cluster gets its own kubeconfig in `.tilt-dev/kubeconfig`, so your current
kube context is never changed. Open http://localhost:8080 and sign in with
"Dex (test users)" as `alice@example.com` or `bob@example.com`, password
`password`, or with the development login. alice is an admin user here and
gets the Instance pages; bob does not.

| Tilt resource | What it is | Starts |
| ------------- | ---------- | ------ |
| `ui-build`, `compile` | builds the UI and a Linux `faros`, synced into the running pod | on change |
| `faros` | the server from `deploy/chart` with `values-dev.yaml`; :8080, Dex on :5556 | always |
| `faros-postgres` | in-cluster Postgres, forwarded to 127.0.0.1:5434 | always |
| `dev-runner` | a runner on your machine, registered as `tilt-runner` through the API (`hack/dev-runner.sh`) | always |
| `webhook-relay` | forwards the smee.io channel, when `make dev-webhook-relay` has made one | when configured |
| `proto` | `make proto` and the UI types | by hand |
| `cluster-agent` | builds both images and installs `deploy/agent-chart` as runner `tilt-agent`, label `cluster` (`hack/dev-agent.sh`) | by hand |
| `ui-dev` | Vite on :5173 with hot reload | by hand |

A Go change is compiled on the host and synced into the pod, which restarts in
a few seconds. Reviews sent to the cluster agent run in pods without a model
login, so add a model credential in the UI first, or put `ANTHROPIC_API_KEY`
in a Secret in the agent's namespace and set `FAROS_DEV_AGENT_ENV_SECRET` to
its name.

### 3. Tests only

```sh
make test             # go test -race ./...; the store's tests skip without Postgres
make test-db          # the same, with a throwaway Postgres for the store's tests
make verify           # what CI runs: see "Before you open a pull request"
```

`hack/with-postgres.sh` starts the throwaway Postgres: from local server
binaries when they are installed, otherwise in Docker. To run one package
against it:

```sh
hack/with-postgres.sh go test -race ./pkg/store/... -run TestDigest
```

Set `FAROS_TEST_DATABASE_URL` to use a database you already run instead. The
tests that drive the real Claude Code CLI are skipped unless asked for:

```sh
FAROS_LIVE_HARNESS=1 go test ./pkg/runner -run Live -v
```

## Where things are

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/code-map-dark.svg">
  <img alt="Code map: the API pipeline from protos to generated Go, Swagger and UI types; cmd/faros and pkg/cli; pkg/server with its parts; pkg/store, pkg/codeprovider/github, pkg/tunnel, pkg/runner, pkg/agent and the embedded UI" src="docs/images/code-map-light.svg">
</picture>

| Path | What |
| ---- | ---- |
| `cmd/faros` | the one binary: server, runner, cluster agent and CLI |
| `pkg/cli` | its commands; `pkg/client` dials the server for them |
| `pkg/server` | the control plane: API services, sign-in, webhooks, dispatch, reviews, follow-ups, digests, downloads |
| `pkg/store` | Postgres access, `migrations/*.sql` (embedded), row-level security in `scope.go` |
| `pkg/codeprovider/github` | GitHub: apps, installations, pull requests, comments, commits |
| `pkg/tunnel` | the reverse dialer: a runner dials out, the server calls it back |
| `pkg/runner` | checkout, the harness adapter (`claude.go`), the runner as a launchd or systemd service |
| `pkg/agent` | the cluster agent: one pod per review, each running `pkg/runner` |
| `pkg/secrets` | sealing stored credentials with the encryption key |
| `api/proto/faros/v1` | the API, the source of truth |
| `api/gen`, `api/openapi` | generated from the protos; never edited by hand |
| `ui/` | React, TypeScript and Vite; `ui/dist` is embedded by `ui/embed.go` |
| `deploy/chart`, `deploy/agent-chart` | the server and cluster agent Helm charts |
| `hack/` | dev scripts, Prow job script, pinned tools, the diagram generator |

## Common changes

**The API.** Edit `api/proto/faros/v1/*.proto`, then regenerate and commit
everything generated:

```sh
make proto            # Go, gRPC, gateway and api/openapi/faros.swagger.json
cd ui && npm run gen  # ui/src/api/schema.ts from the Swagger spec
```

CI fails if generated code is out of date (`make verify-proto`).

**The database.** Add a file to `pkg/store/migrations/` with the next number,
`NNNN_what.sql`. Migrations run in order at server start, and never edit one
that has been released: it has already run somewhere. A table that belongs to
an organization gets an `org_id` and the same policy as the others, so
Postgres keeps organizations apart:

```sql
ALTER TABLE things ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant ON things USING (org_id = (SELECT reagent_current_org()));
```

The `reagent_` names in the database predate the rename to faros and stay as
they are. `TestMigrationNumbersAreUnique` fails if two migrations share a
number, and `pkg/store/rls_test.go` is where to prove a new table is isolated.

**The UI.** `ui/src/pages/` has one file per page, `ui/src/components/` the
shell and shared pieces, `ui/src/styles.css` the design tokens (sea ink,
harbour teal and lamplight; see the comment at its top). Type-check with
`cd ui && npm run typecheck`.

**The diagrams.** The images in this file and the README are drawn by
`hack/docs/diagrams.py` in the UI's colours, each in a light and a dark
version. Edit the script, then run `make diagrams`; do not edit the SVGs.

## Before you open a pull request

```sh
make verify
```

It builds the UI, checks gofmt and that generated code is current, lints both
charts, runs `go vet` and `go build`, and runs every test against a throwaway
Postgres. It is exactly the `pull-faros-verify` job.

CI is the railgrid Prow at https://prow-dev.railgrid.ai; the jobs are in
[.prow.yaml](.prow.yaml) and the runbook is
[hack/ci/prow/README.md](hack/ci/prow/README.md). A pull request runs two
jobs: `pull-faros-verify` and `pull-faros-image`, which builds the production
image and starts the binary from it. On the pull request:

| Comment | Effect |
| ------- | ------ |
| `/test all`, `/retest` | run all jobs, or re-run the failed ones |
| `/ok-to-test` | a faros-dev member allows tests on a PR from outside the org |
| `/approve` | an approver from [OWNERS](OWNERS); needed on every PR, your own too |
| `/hold`, `/hold cancel` | stop or resume merging |

Tide merges once the PR is approved and every check is green.

## Releasing

Push a version tag: `git tag v0.1.0 && git push origin v0.1.0`. The `publish`
workflow builds `ghcr.io/faros-dev/faros` and `ghcr.io/faros-dev/faros-runner`
for amd64 and arm64, pushes both charts to `oci://ghcr.io/faros-dev/charts`,
and attaches the binaries to the GitHub release. The README's Development
section has the details.

## When something is off

| Symptom | Look at |
| ------- | ------- |
| A runner shows offline | `bin/faros runner status` on its machine: registration, service and the end of its log |
| `database user ... may not create roles` | the user needs `CREATEROLE` once, or an admin runs the two statements in the error |
| Pull requests never show up | **Recent deliveries** on the GitHub Apps page; locally, the webhook relay |
| `make dev-postgres` fails | a container named `faros-postgres` in another state: `docker rm -f faros-postgres` |
| Port 8080 in use | `--listen` and `--external-url`, or the `FAROS_LISTEN` and `FAROS_EXTERNAL_URL` variables |
| Generated code is stale in CI | `make proto && (cd ui && npm run gen)`, then commit |
