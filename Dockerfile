FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY main.go ./
COPY task/ task/
COPY utils/ utils/
COPY web/ web/
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/cfst . \
    && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/cfst-web ./web

FROM alpine:3.22
RUN apk add --no-cache ca-certificates
WORKDIR /app
COPY --from=build /out/cfst /out/cfst-web ./
COPY ip.txt ipv6.txt ./
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/app/cfst-web"]
CMD ["-listen", "0.0.0.0:8080"]
