FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /battle-center-sync .

FROM scratch
COPY --from=build /battle-center-sync /battle-center-sync
EXPOSE 8099
ENTRYPOINT ["/battle-center-sync"]
