# One Dockerfile for every platform program. Pick which with --build-arg CMD=api|stream|canary|router.
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG CMD=api
# Static binary, no debug info: keeps the image tiny.
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/app ./cmd/${CMD}

# distroless/static: no shell, no package manager, but has CA certificates (needed for Azure SQL TLS).
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/app /app
USER nonroot:nonroot
ENTRYPOINT ["/app"]
