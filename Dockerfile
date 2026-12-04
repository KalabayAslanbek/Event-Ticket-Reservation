# Images of the ticket service (target "server") and the load generator
# (target "loadgen"). The build stage compiles static binaries; the final
# images contain nothing else, so they start in milliseconds and are a few
# megabytes each.

# Pinned patch version, like the PostgreSQL image, for reproducible builds.
FROM golang:1.27.4 AS build
WORKDIR /src

# Dependencies first: this layer is reused as long as go.mod and go.sum do not change.
COPY go.mod go.sum ./
RUN go mod download

COPY cmd ./cmd
COPY internal ./internal
# CGO_ENABLED=0 gives statically linked binaries that run without a C library.
RUN CGO_ENABLED=0 go build -trimpath -o /out/ ./cmd/server ./cmd/loadgen

FROM scratch AS loadgen
COPY --from=build /out/loadgen /loadgen
# Unprivileged user (nobody); scratch has no /etc/passwd, so the numeric id is used.
USER 65534:65534
ENTRYPOINT ["/loadgen"]

# Last stage, so that a plain "docker build ." produces the service.
FROM scratch AS server
COPY --from=build /out/server /server
USER 65534:65534
EXPOSE 8080
ENTRYPOINT ["/server"]
