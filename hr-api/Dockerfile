# hr-api — stateful HR REST service (SQLite). Replaces the former stateless mock.
FROM golang:1.25 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# CGO is not needed: modernc.org/sqlite is pure Go.
RUN CGO_ENABLED=0 GOOS=linux go build -o /out/hr-api .

FROM gcr.io/distroless/static-debian12
WORKDIR /app
COPY --from=build /out/hr-api /app/hr-api
ENV HR_API_PORT=8080
ENV HR_DB_PATH=/data/hr.db
VOLUME ["/data"]
EXPOSE 8080
ENTRYPOINT ["/app/hr-api"]
