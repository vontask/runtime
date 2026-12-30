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
    -X github.com/vontask/runtime/internal/build.commit=$COMMIT" -o /out/runtime-agent ./cmd/runtime-agent

FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=binary /out/runtime-agent /usr/local/bin/runtime-agent
COPY LICENSE /usr/share/runtime/LICENSE
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/runtime-agent"]
CMD ["run"]
