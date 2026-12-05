FROM node:22-alpine AS web
WORKDIR /src/dashboard
COPY dashboard/package*.json ./
RUN npm ci
COPY dashboard/ ./
RUN npx nuxt generate && mkdir -p /out && cp -r .output/public/. /out/

FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /out/ web/dist/
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /hookyard ./cmd/hookyard

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /hookyard /hookyard
VOLUME /data
ENV HOOKYARD_DB=/data/hookyard.db HOOKYARD_ADDR=:8080
EXPOSE 8080
ENTRYPOINT ["/hookyard"]
CMD ["serve"]
