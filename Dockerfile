# frontend build (runs on the build platform, output is arch-independent)
FROM --platform=$BUILDPLATFORM node:25-alpine@sha256:bdf2cca6fe3dabd014ea60163eca3f0f7015fbd5c7ee1b0e9ccb4ced6eb02ef4 AS frontend-builder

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
    -o /out/secret-api ./cmd/server
RUN go build -trimpath -mod=readonly -buildvcs=false -ldflags="-s -w" \
    -o /out/healthcheck ./cmd/healthcheck

# runtime
FROM gcr.io/distroless/static:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5

WORKDIR /app

COPY --from=builder --chown=nonroot:nonroot /out/secret-api /app/secret-api
COPY --from=builder --chown=nonroot:nonroot /out/healthcheck /app/healthcheck

EXPOSE 8080
ENV PORT=8080

ENTRYPOINT ["/app/secret-api"]
