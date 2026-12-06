# syntax=docker/dockerfile:1
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/backend ./cmd/backend

# distroless: no shell, no package manager, runs as non-root. The binary carries
# its own healthcheck subcommand because there is no curl in this image.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/backend /app/backend
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/app/backend"]
