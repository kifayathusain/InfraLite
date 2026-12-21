FROM node:24.22.0-alpine AS web
WORKDIR /src
COPY web/package*.json web/
RUN npm --prefix web ci
COPY web/ web/
RUN npm --prefix web run build

FROM golang:1.25.7-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
COPY --from=web /src/internal/webui/dist/ internal/webui/dist/
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/infralite ./cmd/server

FROM alpine:3.23 AS runtime
RUN addgroup -S -g 10001 infralite && adduser -S -D -H -u 10001 -G infralite infralite && mkdir /data && chown infralite:infralite /data
COPY --from=build /out/infralite /usr/local/bin/infralite
USER 10001:10001
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/infralite"]

FROM runtime AS compose
USER root
RUN apk add --no-cache docker-cli docker-cli-compose
USER 10001:10001

FROM runtime AS recovery
USER root
RUN apk add --no-cache postgresql18-client
USER 10001:10001

FROM runtime AS full
USER root
RUN apk add --no-cache docker-cli docker-cli-compose postgresql18-client
USER 10001:10001

FROM runtime AS core

