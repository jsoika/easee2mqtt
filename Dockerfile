# Builder: the module requires Go >= 1.24 because paho.mqtt.golang v1.5 and
# golang.org/x/net do. golang:1.22-alpine would not compile the dependencies.
FROM golang:1.25-alpine AS build

WORKDIR /src

# Dependencies first so the module cache survives source-only changes.
COPY go.mod go.sum ./
RUN go mod download

COPY cmd ./cmd
COPY src ./src

# Static build: the runtime image contains no libc.
ENV CGO_ENABLED=0
RUN go build -trimpath -ldflags="-s -w" -o /out/easee2mqtt ./cmd/easee2mqtt

FROM gcr.io/distroless/static:nonroot

COPY --from=build /out/easee2mqtt /easee2mqtt

# /healthz
EXPOSE 8080

# No shell and no curl in distroless, so the binary probes itself.
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD ["/easee2mqtt", "-healthcheck"]

USER nonroot:nonroot
ENTRYPOINT ["/easee2mqtt"]
