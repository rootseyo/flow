FROM --platform=$BUILDPLATFORM node:24-bookworm-slim@sha256:873f586f3794f52281bd039bf02c048a0be08fde619338f9941bad1eb6b34530 AS ui
WORKDIR /src/web
COPY web/package*.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.27.4-bookworm@sha256:ce59b41415e2524ae99926fe1f37ce48ba8c194dcbd2a56a65436cdcefa2bd34 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=ui /src/web/dist web/dist
ARG TARGETOS=linux
ARG TARGETARCH
ARG VERSION=0.1.0-dev
ARG REVISION=unknown
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -mod=readonly -trimpath -ldflags="-s -w -X github.com/BrightNetworks-kr/B-Flow/internal/app.Version=$VERSION -X github.com/BrightNetworks-kr/B-Flow/internal/app.Revision=$REVISION" -o /out/brightflow ./cmd/brightflow

RUN sh scripts/build-agents.sh /out/agent-downloads "$VERSION"

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
LABEL org.opencontainers.image.title="BrightFlow" org.opencontainers.image.vendor="BrightNetworks" org.opencontainers.image.licenses="LicenseRef-BrightFlow-Proprietary" org.opencontainers.image.source="https://github.com/BrightNetworks-kr/B-Flow"
COPY --from=build /out/brightflow /brightflow
COPY --from=build /out/agent-downloads /agent-downloads
COPY LICENSE NOTICE THIRD_PARTY_LICENSES.txt /licenses/
USER 65532:65532
EXPOSE 8080
HEALTHCHECK --interval=15s --timeout=4s --start-period=20s CMD ["/brightflow","healthcheck"]
ENTRYPOINT ["/brightflow"]
