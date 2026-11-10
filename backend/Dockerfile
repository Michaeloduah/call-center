# syntax=docker/dockerfile:1
# Builds the API and the operations CLI as static binaries in a minimal, non-root image.

FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ENV CGO_ENABLED=0
RUN go build -trimpath -ldflags="-s -w" -o /out/api ./cmd/api \
 && go build -trimpath -ldflags="-s -w" -o /out/cli ./cmd/cli

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/api /out/cli /
USER nonroot:nonroot
EXPOSE 8080
# The image has no shell or curl, so the CLI checks readiness itself.
HEALTHCHECK --interval=15s --timeout=5s --start-period=20s --retries=3 \
  CMD ["/cli", "healthcheck", "http://127.0.0.1:8080/readyz"]
ENTRYPOINT ["/api"]
