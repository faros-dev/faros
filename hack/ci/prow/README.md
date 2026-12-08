# Prow CI

Prow runs on the railgrid-dev cluster at https://prow-dev.railgrid.ai (log in
with GitHub; railgrid org members only). It serves github.com/faros-dev/faros
through the railgrid-prow GitHub App, which must be installed on the
faros-dev organization. Its deployment and configuration live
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
| `pull-faros-verify` | `make verify`: generated code is current, gofmt, vet, chart lint, the UI build, and all tests. The store's tests run against a Postgres started inside the pod (`hack/with-postgres.sh`) |
| `pull-faros-image` | `make image`, then starts the binary from the image (Docker inside the job pod, privileged) |

Run `make verify` before opening a pull request; it is exactly what the first
job does. It needs Go, Node, helm, and either Postgres server binaries or
Docker.

The image is `ghcr.io/railgrid/railgrid-ci`, built by railgrid/railgrid
(`hack/ci/prow/image/` there). Its Go must be at least the `go` line of
`go.mod`; a newer `go` line still works (the toolchain is downloaded), only
slower. To move to a new image version, change the tag in `.prow.yaml`.

## Cloning

github.com/faros-dev/faros is public, so clonerefs clones it anonymously over
HTTPS: the jobs set no `clone_uri` and job pods hold no credential for it. If
the repository ever goes private, give the jobs a read-only deploy key the way
`railgrid/switchboard` does (`railgrid/ops`, `cicd/README.md`, "Private
repositories").

## Working with it

| Comment on a PR | Effect |
| --------------- | ------ |
| `/test all` or `/test pull-faros-verify` | Run all jobs, or one |
| `/retest` | Re-run failed jobs |
| `/ok-to-test` | faros-dev org member: allow tests on a PR from outside the org |
| `/approve`, `/approve cancel` | Approver from `OWNERS`: add or remove `approved` |
| `/hold`, `/hold cancel` | Stop or resume merging |
| `/override pull-faros-<job>` | Approver: waive a job on this PR |

Tide merges a PR when it has `approved`, no `do-not-merge/*` label, and every
status on it is green. `approved` always takes an explicit `/approve`, also on
an approver's own PR.
