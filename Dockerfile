FROM golang:1.26-alpine AS build
ARG GOPROXY=https://proxy.golang.org,direct
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY webmap ./webmap
ARG APP_REVISION=dev
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=$APP_REVISION" -o /out/teslamate-message-push .
RUN mkdir -p /out/data && touch /out/data/.keep && \
    cp "$(go list -m -f '{{.Dir}}' github.com/qichengzx/coordtransform)/LICENSE" /out/coordtransform.LICENSE

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/teslamate-message-push /teslamate-message-push
COPY --from=build /out/coordtransform.LICENSE /licenses/coordtransform
COPY --chown=65532:65532 --from=build /out/data /data
USER 65532:65532
ENTRYPOINT ["/teslamate-message-push"]
