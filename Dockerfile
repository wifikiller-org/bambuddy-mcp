FROM golang:1.27.5-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -mod=readonly -trimpath -ldflags="-s -w -X main.buildVersion=$(cat VERSION)" -o /server ./cmd/server
# A named volume mounted at /state inherits this ownership on first use.
RUN mkdir -p /out/state
FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ffmpeg ca-certificates \
    && rm -rf /var/lib/apt/lists
COPY --from=build /server /server
COPY --from=build --chown=65532:65532 /out/state /state
EXPOSE 8080
USER 65532:65532
ENTRYPOINT ["/server"]
