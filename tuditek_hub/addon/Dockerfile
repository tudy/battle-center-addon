# Builds the hub from the repository root (cmd/hub), static, no C compiler needed.
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/hub ./cmd/hub

FROM alpine:3.20
COPY --from=build /out/hub /usr/local/bin/hub
COPY addon/run.sh /usr/local/bin/run.sh
EXPOSE 8097 8096
CMD ["sh", "/usr/local/bin/run.sh"]
