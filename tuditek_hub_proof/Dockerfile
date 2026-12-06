FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY *.go ./
COPY web ./web
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /hub-proof .

FROM scratch
COPY --from=build /hub-proof /hub-proof
EXPOSE 8098
ENTRYPOINT ["/hub-proof"]
