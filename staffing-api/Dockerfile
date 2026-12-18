# staffing-api — stateful staffing REST service (SQLite). Replaces the former stateless mock.
FROM golang:1.25 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# CGO is not needed: modernc.org/sqlite is pure Go.
RUN CGO_ENABLED=0 GOOS=linux go build -o /out/staffing-api .

FROM gcr.io/distroless/static-debian12
WORKDIR /app
COPY --from=build /out/staffing-api /app/staffing-api
ENV STAFFING_API_PORT=8080
ENV STAFFING_DB_PATH=/data/staffing.db
VOLUME ["/data"]
EXPOSE 8080
ENTRYPOINT ["/app/staffing-api"]
