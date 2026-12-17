FROM golang:1.27.5-alpine3.25 AS build
WORKDIR /src
COPY go.mod go.sum* ./
RUN go mod download
COPY . .
# Build id is stable for identical inputs and changes when the agent can change.
RUN BUILD=$( { go version; { find cmd internal -type f -name '*.go'; printf '%s\n' go.mod go.sum Dockerfile; } | sort -u | xargs sha256sum; } | sha256sum | cut -c1-12) && \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X thetherian/internal/version.Build=${BUILD}" -o /out/thetherian-server ./cmd/server && \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X thetherian/internal/version.Build=${BUILD}" -o /out/thetherian-agent ./cmd/agent && \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/auth-bootstrap ./cmd/auth-bootstrap && \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/pki-init ./cmd/pki-init && \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/webtls-renew ./cmd/webtls-renew

FROM alpine:3.25
RUN apk add --no-cache netcat-openbsd
RUN addgroup -S thetherian && adduser -S -G thetherian thetherian && mkdir -p /data /app/migrations && chown -R thetherian:thetherian /data
WORKDIR /app
COPY --from=build /out/thetherian-server /usr/local/bin/thetherian-server
COPY --from=build /out/thetherian-agent /usr/local/bin/thetherian-agent
COPY --from=build /out/auth-bootstrap /usr/local/bin/auth-bootstrap
COPY --from=build /out/pki-init /usr/local/bin/pki-init
COPY --from=build /out/webtls-renew /usr/local/bin/webtls-renew
COPY migrations /app/migrations
COPY go.mod package-lock.json Dockerfile compose.yaml /app/
USER thetherian
EXPOSE 80 443 44322 44323
ENTRYPOINT ["/usr/local/bin/thetherian-server"]