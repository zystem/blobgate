# The storage module as a static program in an image with nothing else in it: no shell, no package manager, a user that is not root, and nothing to write (the module keeps no state on a disk).
# The program is built on the machine that builds the image, for the machine the image is for (no emulation): `docker buildx build --platform linux/amd64,linux/arm64`.
# Both base images are named by tag and pinned by the digest of the index (the same image for amd64 and arm64); Dependabot updates both. The Go of the first is the one in go.mod.

FROM --platform=$BUILDPLATFORM golang:1.26.12-alpine@sha256:4d2cf55d41880773be5cf6ad35fbdd53d3555d44e476a7892594482eac973bbe AS build
ARG TARGETOS=linux
ARG TARGETARCH
ARG VERSION=dev
ARG REVISION=unknown
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -buildvcs=false -ldflags="-s -w -X main.version=${VERSION} -X main.commit=${REVISION}" -o /out/blobgate ./cmd/blobgate

FROM gcr.io/distroless/static:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
ARG VERSION=dev
ARG REVISION=unknown
LABEL org.opencontainers.image.title="blobgate" \
      org.opencontainers.image.description="A blob storage service: blocks on any server rclone can talk to, mirrored, checked by SHA-256, for many tenants" \
      org.opencontainers.image.source="https://github.com/zystem/blobgate" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${REVISION}"
COPY --from=build /out/blobgate /blobgate
USER 65532:65532
EXPOSE 18090 18091
ENTRYPOINT ["/blobgate"]
