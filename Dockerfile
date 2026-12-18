# 多阶段极简 Go 容器镜像构建（支持 docker / podman 多架构构建）
FROM golang:1.24-alpine AS builder
WORKDIR /src
ENV CGO_ENABLED=0
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TARGETOS=linux
ARG TARGETARCH=amd64
RUN GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -ldflags="-s -w" -o /out/jira-plugin ./cmd/jira-plugin

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata
ENV TZ=Asia/Shanghai PORT=8080
WORKDIR /app
COPY --from=builder /out/jira-plugin /app/jira-plugin
EXPOSE 8080
ENTRYPOINT ["/app/jira-plugin"]
