FROM postgres:18.7-alpine@sha256:0115267ab5a509022df9319c77be365cef335adb71556c75f60f5360ee247e71

# Apply Alpine security updates before the upstream image is rebuilt.
RUN apk upgrade --no-cache busybox krb5-libs libcrypto3 libssl3
