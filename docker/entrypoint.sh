#!/bin/sh
set -eu

export TZ="${TZ:-Asia/Shanghai}"
mkdir -p /data /var/log/nginx /run

# Nginx 负责 48987 端口上的控制台与两个项目的子路径路由。
nginx -g 'daemon on;'

# Go 网关负责控制台 API、项目进程管理与定时任务。
exec /usr/local/bin/gateway
