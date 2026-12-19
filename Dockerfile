FROM golang:1.27-alpine3.24 AS buildbase

WORKDIR /app
RUN apk add --no-cache git gcc musl-dev sqlite-dev
ENV GOFLAGS="-tags=linux,libsqlite3,sqlite_fts5,gomailnotpl,skipIntegration"
ADD *.go go.mod go.sum /app/
ADD pkgs/ /app/pkgs/
ADD testdata/ /app/testdata/
ADD templates/ /app/templates/
ADD leaflet/ /app/leaflet/
ADD maplibre/ /app/maplibre/
ADD hlsjs/ /app/hlsjs/
ADD dbmigrations/ /app/dbmigrations/
ADD strings/ /app/strings/
ADD plugins/ /app/plugins/
ADD logo/ /app/logo/

FROM buildbase AS build

RUN --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,target=/go/pkg/mod \
    go build -ldflags '-w -s' -o GoBlog

FROM build AS test

COPY demo/config.yml demo/seed.sql demo/*.gpx /app/demo/
RUN go test -timeout 300s -failfast -cover ./...

FROM alpine:3.25 AS runtime

WORKDIR /app
VOLUME /app/config
VOLUME /app/data
EXPOSE 80
EXPOSE 443
EXPOSE 8080
CMD ["GoBlog"]
HEALTHCHECK --interval=1m --timeout=10s CMD GoBlog healthcheck
ENV GOMEMLIMIT=100MiB
RUN apk add --no-cache tzdata tor sqlite-libs \
 && rm -rf /usr/share/tor
COPY templates/ /app/templates/

FROM runtime AS base

COPY --from=build /app/GoBlog /bin/

FROM runtime AS tools

RUN apk add --no-cache curl bash git sqlite
COPY --from=base /bin/GoBlog /bin/
