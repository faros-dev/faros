# Prow CI

Prow runs on the railgrid-dev cluster at https://prow-dev.railgrid.ai (log in
with GitHub; railgrid org members only). Its deployment and configuration live
in `railgrid/ops` (`cicd/apps/railgrid-dev/prow/`). This repository owns the
job definitions and what they run. The one GitHub Actions workflow,
`.github/workflows/publish.yaml`, tests nothing: it publishes the images and
charts when a version tag is pushed.

| File | What |
| ---- | ---- |
| `/.prow.yaml` | The jobs: name, trigger, image, resources. Read from the PR's own HEAD |
| `hack/ci/prow/job.sh` | What each job runs. One `case` per job, each a Makefile target |
| `/OWNERS` | Who can approve |

| Job | Runs |
| --- | ---- |
| `pull-reagent-verify` | `make verify`: generated code is current, gofmt, vet, chart lint, the UI build, and all tests. The store's tests run against a Postgres started inside the pod (`hack/with-postgres.sh`) |
| `pull-reagent-image` | `make image`, then starts the binary from the image (Docker inside the job pod, privileged) |

Run `make verify` before opening a pull request; it is exactly what the first
job does. It needs Go, Node, helm, and either Postgres server binaries or
Docker.

The image is `ghcr.io/railgrid/railgrid-ci`, built by railgrid/railgrid
(`hack/ci/prow/image/` there). Its Go must be at least the `go` line of
`go.mod`; a newer `go` line still works (the toolchain is downloaded), only
slower. To move to a new image version, change the tag in `.prow.yaml`.

## Cloning a private repository

Job pods hold no GitHub App key, so they cannot clone this repository over
HTTPS. Every job sets `clone_uri` to the SSH URL and names the Secret
`reagent-clone-key` in `decoration_config.ssh_key_secrets`. The Secret lives
in the `test-pods` namespace of the railgrid-dev cluster and holds the private
half of a read-only deploy key of this repository. It is defined in
`railgrid/ops` (`cicd/apps/railgrid-dev/prow/clone-keys.yaml`); the steps to
create the key are in that repository's `cicd/README.md`, "Private
repositories".

The key is mounted into pods that run pull request code, the privileged image
job included. It can read this one repository and nothing else; keep it that
way (never a write key, never a personal or organization-wide credential).

## Working with it

| Comment on a PR | Effect |
| --------------- | ------ |
| `/test all` or `/test pull-reagent-verify` | Run all jobs, or one |
| `/retest` | Re-run failed jobs |
| `/ok-to-test` | Org member: allow tests on a PR from outside the org |
| `/approve`, `/approve cancel` | Approver from `OWNERS`: add or remove `approved` |
| `/hold`, `/hold cancel` | Stop or resume merging |
| `/override pull-reagent-<job>` | Approver: waive a job on this PR |

Tide merges a PR when it has `approved`, no `do-not-merge/*` label, and every
status on it is green. `approved` always takes an explicit `/approve`, also on
an approver's own PR.
