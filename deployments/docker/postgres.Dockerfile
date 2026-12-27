# The upstream image ships gosu 1.20 built with an old Go. Build the same
# commit with the Go version that BrightFlow uses.
FROM golang:1.27.5-bookworm@sha256:d545147393d9f53226bb60624f0f53a6173493c9d3eb456ec800e15b9152036e AS gosu
RUN CGO_ENABLED=0 GOBIN=/out go install -trimpath github.com/tianon/gosu@29b939aa5bd4dc588af765b8248f6e39150d2565

FROM postgres:18.7-alpine@sha256:0115267ab5a509022df9319c77be365cef335adb71556c75f60f5360ee247e71

# Apply Alpine security updates before the upstream image is rebuilt.
RUN apk upgrade --no-cache busybox krb5-libs libcrypto3 libssl3
COPY --from=gosu /out/gosu /usr/local/bin/gosu
RUN gosu nobody true
