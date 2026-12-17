# frontend build (runs on the build platform, output is arch-independent)
FROM --platform=$BUILDPLATFORM node:20-alpine@sha256:fb4cd12c85ee03686f6af5362a0b0d56d50c58a04632e6c0fb8363f609372293 AS frontend-builder

WORKDIR /src/web
COPY web/package.json web/package-lock.json* ./
RUN npm ci
COPY web .
RUN npm run build

# backend build (runs on the build platform, cross-compiles for the target)
FROM --platform=$BUILDPLATFORM golang:1.26-alpine@sha256:4d2cf55d41880773be5cf6ad35fbdd53d3555d44e476a7892594482eac973bbe AS builder

ARG TARGETOS TARGETARCH
ENV CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY cmd ./cmd
COPY internal ./internal

# Frontend build output and static assets are embedded into the binary
COPY web/embed.go web/robots.txt ./web/
COPY --from=frontend-builder /src/web/static/dist ./web/static/dist

RUN go build -trimpath -mod=readonly -buildvcs=false -ldflags="-s -w" \
    -o /out/healthcheck ./cmd/healthcheck

# Version stamped into the server, set with --build-arg VERSION=v1.2.3.
# Declared late so a new value only rebuilds the server.
ARG VERSION=dev
RUN go build -trimpath -mod=readonly -buildvcs=false \
    -ldflags="-s -w -X github.com/smallwat3r/secretapi/internal/version.Version=${VERSION}" \
    -o /out/secret-api ./cmd/server

# runtime
FROM gcr.io/distroless/static:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5

WORKDIR /app

COPY --from=builder --chown=nonroot:nonroot /out/secret-api /app/secret-api
COPY --from=builder --chown=nonroot:nonroot /out/healthcheck /app/healthcheck

EXPOSE 8080
ENV PORT=8080

ENTRYPOINT ["/app/secret-api"]
