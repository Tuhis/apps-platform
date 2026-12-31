FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod main.go ./
RUN CGO_ENABLED=0 go build -ldflags="-s -w" -o /out/app .

# Nothing but the server and the pages.
FROM scratch
COPY --from=build /out/app /app
COPY public /public
USER 1000
CMD ["/app"]
