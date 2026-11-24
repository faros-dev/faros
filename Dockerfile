# Two images from one build of the binary:
#
#   docker build .                   the server (also the cluster agent): one
#                                    static binary in a distroless base
#   docker build --target runner .   what a cluster agent starts for each
#                                    review: the binary plus git and the harness
FROM node:24-alpine AS ui
WORKDIR /src/ui
COPY ui/package.json ui/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY ui/ ./
RUN npm run build

FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=ui /src/ui/dist ui/dist
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath \
    -ldflags "-s -w -X github.com/railgrid/reagent/pkg/version.Version=${VERSION}" \
    -o /out/reagent ./cmd/reagent

# The runner image. It runs as the unprivileged `node` user (uid 1000), with a
# read-only root filesystem when started by the agent, so nothing here may
# need to write outside HOME, /work and /tmp at run time.
FROM node:24-bookworm-slim AS runner
# Pinned: a new harness version is a change to how reviews behave.
ARG CLAUDE_CODE_VERSION=2.1.330
RUN apt-get update && apt-get install -y --no-install-recommends git ca-certificates \
    && rm -rf /var/lib/apt/lists/* \
    && npm install -g --no-audit --no-fund @anthropic-ai/claude-code@${CLAUDE_CODE_VERSION} \
    && npm cache clean --force
COPY --from=build /out/reagent /usr/local/bin/reagent
USER 1000:1000
ENV HOME=/home/node
ENTRYPOINT ["reagent"]
CMD ["runner", "pod"]

# The server image. Last, so it is what a plain `docker build .` produces.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/reagent /reagent
ENTRYPOINT ["/reagent"]
CMD ["server"]
