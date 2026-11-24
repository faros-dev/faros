#!/usr/bin/env bash
# Body of every Prow job in .prow.yaml: `hack/ci/prow/job.sh <job>`.
#
# Each case is the Makefile target a developer runs locally; nothing is
# defined only here. Runs as the unprivileged `ci` user from the repo root
# (runner.sh of the railgrid/railgrid CI image).
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"

job="${1:?usage: job.sh <job>}"
echo "== job=${job} go=$(go env GOVERSION) node=$(node --version) commit=$(git rev-parse --short HEAD)"

case "${job}" in
  # Generated code, formatting, vet, chart lint, the UI build, and every test
  # including the store's, which run against a Postgres started in the pod.
  verify)
    make verify
    ;;

  # Both production images build from a clean checkout and what is in them starts.
  image)
    docker info --format '== docker {{.ServerVersion}}'
    make image IMAGE=reagent:ci
    docker run --rm reagent:ci version
    # The runner image: the binary and the harness both start as the
    # unprivileged user, on a read-only root filesystem as in a run pod.
    make image-runner RUNNER_IMAGE=reagent-runner:ci
    docker run --rm --read-only --tmpfs /tmp --tmpfs /home/node reagent-runner:ci version
    docker run --rm --read-only --tmpfs /tmp --tmpfs /home/node --entrypoint claude reagent-runner:ci --version
    ;;

  *)
    echo "unknown job: ${job}" >&2
    exit 2
    ;;
esac
