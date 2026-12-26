FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go page.html ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /chat-test .

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /chat-test /chat-test
ENTRYPOINT ["/chat-test"]
