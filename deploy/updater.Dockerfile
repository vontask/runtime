# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS binary
WORKDIR /source
COPY go.mod go.sum ./
RUN go mod download
COPY api/ api/
COPY cmd/ cmd/
COPY internal/ internal/
ARG TARGETOS TARGETARCH VERSION COMMIT
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w \
    -X github.com/vontask/runtime/internal/build.version=$VERSION \
    -X github.com/vontask/runtime/internal/build.commit=$COMMIT" -o /out/runtime-updater ./cmd/runtime-updater && \
    mkdir /out/requests /out/status

# The updater runs as root, because whoever may use the Docker socket is as powerful as root anyway.
FROM gcr.io/distroless/static-debian13
COPY --from=binary /out/runtime-updater /usr/local/bin/runtime-updater
# A new named volume takes the owner of the directory it is mounted on, and only the component writes requests.
COPY --from=binary --chown=65532:65532 /out/requests /var/lib/runtime/updates/requests
COPY --from=binary /out/status /var/lib/runtime/updates/status
COPY LICENSE /usr/share/runtime/LICENSE
ENV RUNTIME_UPDATER_DIRECTORY=/var/lib/runtime/updater RUNTIME_UPDATE_DIRECTORY=/var/lib/runtime/updates
ENTRYPOINT ["/usr/local/bin/runtime-updater"]
