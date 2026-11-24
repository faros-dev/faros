# Local development on a kind cluster: `make tilt-up`.
#
# The server runs in the cluster from the same Helm chart used in production.
# The Go binary is compiled on the host and synced into the running container,
# so a code change takes a few seconds.

allow_k8s_contexts('kind-reagent')
load('ext://restart_process', 'docker_build_with_restart')

# Web UI, embedded into the binary.
local_resource(
    'ui-build',
    cmd='cd ui && npm install --no-audit --no-fund && npm run build',
    deps=['ui/src', 'ui/index.html', 'ui/public', 'ui/vite.config.ts', 'ui/tsconfig.json'],
    labels=['build'],
)

# Generated API code. Runs when a proto changes.
local_resource(
    'proto',
    cmd='make proto && cd ui && npm run gen',
    deps=['api/proto'],
    labels=['build'],
    auto_init=False,
)

local_resource(
    'compile',
    cmd='CGO_ENABLED=0 GOOS=linux go build -o build/reagent ./cmd/reagent',
    deps=['cmd', 'pkg', 'api/gen', 'api/openapi', 'ui/dist', 'ui/embed.go', 'go.mod', 'go.sum'],
    resource_deps=['ui-build'],
    labels=['build'],
)

docker_build_with_restart(
    'reagent',
    '.',
    dockerfile='hack/Dockerfile.dev',
    entrypoint=['/app/reagent', 'server'],
    only=['build/reagent'],
    live_update=[sync('build/reagent', '/app/reagent')],
)

# GitHub cannot reach localhost. `make dev-webhook-relay` creates a public
# relay channel and stores its URL; when that file exists, GitHub Apps created
# from this instance send their webhooks there and the relay forwards them.
helm_set = []
webhook_url = str(read_file('.tilt-dev/webhook-url', default='')).strip()
if webhook_url:
    helm_set.append('webhookURL=' + webhook_url)
    local_resource(
        'webhook-relay',
        serve_cmd='npx --yes smee-client --url ' + webhook_url + ' --target http://localhost:8080/webhooks/github',
        resource_deps=['reagent'],
        labels=['reagent'],
    )

k8s_yaml(helm('deploy/chart', name='reagent', values=['deploy/chart/values-dev.yaml'], set=helm_set))

k8s_resource(
    'reagent-postgres',
    port_forwards=['5434:5432'],
    labels=['reagent'],
)
k8s_resource(
    'reagent',
    # 5556 is the Dex sidecar; the browser must reach it at the issuer URL.
    port_forwards=['8080:8080', '5556:5556'],
    resource_deps=['reagent-postgres', 'compile'],
    links=[link('http://localhost:8080', 'UI'), link('http://localhost:8080/swagger', 'Swagger')],
    labels=['reagent'],
)

# A runner on this machine, registered against the dev instance through the
# same "create runner, start with token" path a user follows.
local_resource(
    'dev-runner',
    serve_cmd='hack/dev-runner.sh',
    deps=['pkg/runner', 'pkg/tunnel', 'hack/dev-runner.sh'],
    resource_deps=['reagent'],
    labels=['reagent'],
)

# A cluster agent in the same kind cluster: reviews run in pods instead of on
# this machine. Started by hand, because it builds two images. It registers as
# runner "tilt-agent" with the label "cluster"; send reviews to it with a rule
# whose runner labels include "cluster". Its pods need a model credential.
local_resource(
    'cluster-agent',
    cmd='hack/dev-agent.sh',
    resource_deps=['reagent'],
    labels=['reagent'],
    auto_init=False,
    trigger_mode=TRIGGER_MODE_MANUAL,
)

# UI dev server with hot reload, proxying the API to the cluster. Optional:
# the embedded UI on :8080 is rebuilt on change as well, just slower.
local_resource(
    'ui-dev',
    serve_cmd='cd ui && npm run dev',
    links=[link('http://localhost:5173', 'UI (hot reload)')],
    resource_deps=['ui-build'],
    labels=['reagent'],
    auto_init=False,
)
