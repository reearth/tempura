# syntax=docker/dockerfile:1@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183

FROM --platform=$BUILDPLATFORM golang:1.27-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50 AS base
WORKDIR /src

FROM base AS build

ARG VERSION
ARG COMMIT
ARG BUILD_TIME
ARG TARGETOS
ARG TARGETARCH

RUN --mount=type=cache,target=/go/pkg/mod/,sharing=locked \
    --mount=type=bind,source=go.mod,target=go.mod \
    --mount=type=bind,source=go.sum,target=go.sum \
    go mod download -x

RUN --mount=type=cache,target=/go/pkg/mod/ \
    --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=bind,target=. \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build \
    -ldflags="-w -s \
    -X github.com/reearth/tempura/internal/version.Version=${VERSION} \
    -X github.com/reearth/tempura/internal/version.Commit=${COMMIT} \
    -X github.com/reearth/tempura/internal/version.BuildTime=${BUILD_TIME}" \
    -o /out/tempura ./cmd/tempura


FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5 AS final

WORKDIR /app
COPY --from=build /out/tempura /app/tempura

USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/app/tempura"]
CMD ["-config", "/app/config.yaml", "-plugin-dir", "/app/plugins"]
