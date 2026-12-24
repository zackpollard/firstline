# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM node:24-slim AS web
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.26-trixie AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
COPY --from=web /web/build/ internal/webui/dist/
ARG TARGETOS TARGETARCH VERSION=dev IMAGE=ghcr.io/zackpollard/firstline:0.14.0
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
    -ldflags "-s -w -X github.com/zackpollard/firstline/internal/version.Version=$VERSION -X github.com/zackpollard/firstline/internal/api.Image=$IMAGE" \
    -o /out/firstline ./cmd/firstline

# Debian rather than distroless: Anthropic's installer for Claude Code is a bash
# script, and Claude Code needs glibc. Claude Code itself isn't in this image.
FROM debian:trixie-slim
# Installing all of systemd would also advertise systemctl against the container.
RUN apt-get update \
 && apt-get install -y --no-install-recommends bash ca-certificates curl tini tzdata libsystemd-shared \
 && apt-get download systemd \
 && dpkg-deb --fsys-tarfile systemd_*.deb | tar -x ./usr/bin/journalctl \
 && rm systemd_*.deb \
 && journalctl --version \
 && rm -rf /var/lib/apt/lists/* \
 && chmod 0711 /usr/bin/tini \
 && useradd --uid 10001 --user-group --create-home --home-dir /home/firstline --shell /usr/sbin/nologin firstline \
 && install -d -o firstline -g firstline -m 0750 /data
COPY --from=build /out/firstline /usr/local/bin/firstline
USER firstline
VOLUME /data
EXPOSE 8080
ENV FIRSTLINE_DATA_DIR=/data
HEALTHCHECK --interval=30s --timeout=6s --start-period=2m --start-interval=2s CMD ["firstline", "healthcheck"]
# tini reaps whatever an engine's process leaves behind. It has the server's settings and secrets in its
# environment, and the process of a plugin has the same user. The kernel closes a program to its own
# user if that one may run it and not read it. Docker starts the first program with rights that get
# around that, so the first one is env.
ENTRYPOINT ["/usr/bin/env", "/usr/bin/tini", "--", "firstline"]
CMD ["serve"]
