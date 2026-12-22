# syntax=docker/dockerfile:1
FROM golang:1.27.5-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/luka ./cmd/luka \
 && mkdir /data-skel

FROM gcr.io/distroless/static-debian12:nonroot
LABEL org.opencontainers.image.source="https://github.com/rprecigapuentes/luka" \
      org.opencontainers.image.description="Luka: agent-first personal finance, MCP server" \
      org.opencontainers.image.licenses="AGPL-3.0"
COPY --from=build /out/luka /luka
COPY --from=build --chown=65532:65532 /data-skel /data
ENV LUKA_DB=/data/luka.db
VOLUME /data
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/luka"]
CMD ["serve"]
