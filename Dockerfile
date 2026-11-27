# Two images from one build of the binary:
#
#   docker build .                   the server (also the cluster agent): one
#                                    static binary in a distroless base
#   docker build --target runner .   what a cluster agent starts for each
#                                    review: the binary plus git and the harness
# The UI is the same files on every platform: built on the build machine.
FROM --platform=$BUILDPLATFORM node:24-alpine AS ui
WORKDIR /src/ui
COPY ui/package.json ui/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY ui/ ./
RUN npm run build

# Runs on the build machine's own architecture and cross-compiles for the
# image's. Compiling under emulation instead took most of an hour for arm64.
FROM --platform=$BUILDPLATFORM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=ui /src/ui/dist ui/dist
ARG VERSION=dev
ARG TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
    -ldflags "-s -w -X github.com/railgrid/reagent/pkg/version.Version=${VERSION}" \
    -o /out/reagent ./cmd/reagent

# The binaries the server hands out at /download/ for /install.sh, so a runner
# can be installed from the server alone: Linux and macOS, amd64 and arm64.
# Cross-compiled on the build machine whatever the image's platform, so a
# multi-platform build makes them once and not under emulation.
FROM --platform=$BUILDPLATFORM golang:1.26 AS downloads
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=ui /src/ui/dist ui/dist
ARG VERSION=dev
RUN OUT=/out/downloads VERSION="${VERSION}" hack/build-downloads.sh

# The runner image. It runs as the unprivileged `node` user (uid 1000), with a
# read-only root filesystem when started by the agent, so nothing here may
# need to write outside HOME, /work and /tmp at run time.
FROM node:24-bookworm-slim AS runner
# Pinned: a new harness version is a change to how reviews behave.
ARG CLAUDE_CODE_VERSION=2.1.330
# bubblewrap and socat are what the harness's sandbox is made of on Linux; a
# deep-dive review does not start without them.
RUN apt-get update && apt-get install -y --no-install-recommends git ca-certificates bubblewrap socat \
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
COPY --from=downloads /out/downloads /downloads
ENV REAGENT_DOWNLOADS_DIR=/downloads
ENTRYPOINT ["/reagent"]
CMD ["server"]
