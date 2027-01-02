# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM node:24-alpine AS dashboard
WORKDIR /source/web
COPY web/package.json web/pnpm-lock.yaml ./
RUN npm install --global "$(node -p "require('./package.json').packageManager")" && pnpm install --frozen-lockfile
COPY web/ ./
COPY sdk/dashboard/src/protocol.ts /source/sdk/dashboard/src/protocol.ts
# The build also checks the types of the tests, and one of them connects an earlier SDK.
COPY sdk/dashboard/tests/fixtures/ /source/sdk/dashboard/tests/fixtures/
RUN pnpm build

FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS binary
WORKDIR /source
COPY go.mod go.sum ./
RUN go mod download
COPY api/ api/
COPY cmd/ cmd/
COPY internal/ internal/
COPY sdk/plugin/abi/ sdk/plugin/abi/
ARG TARGETOS TARGETARCH VERSION COMMIT
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w \
    -X github.com/vontask/runtime/internal/build.version=$VERSION \
    -X github.com/vontask/runtime/internal/build.commit=$COMMIT" -o /out/runtime-server ./cmd/runtime-server && \
    mkdir -p /out/assets /out/recovery /out/updates/requests /out/updates/status

FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=binary /out/runtime-server /usr/local/bin/runtime-server
COPY --from=dashboard /source/web/dist /usr/share/runtime/dashboard
# A new named volume takes the owner of the directory it is mounted on.
COPY --from=binary --chown=65532:65532 /out/assets /var/lib/runtime/assets
COPY --from=binary --chown=65532:65532 /out/recovery /var/lib/runtime/recovery
COPY --from=binary --chown=65532:65532 /out/updates/requests /var/lib/runtime/updates/requests
COPY --from=binary /out/updates/status /var/lib/runtime/updates/status
COPY LICENSE /usr/share/runtime/LICENSE
ENV RUNTIME_LISTEN=0.0.0.0:8080 RUNTIME_DASHBOARD_DIR=/usr/share/runtime/dashboard
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/runtime-server"]
