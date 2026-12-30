#!/bin/sh
set -eu

export TZ="${TZ:-Asia/Shanghai}"
mkdir -p /data /run

# Nginx 作为容器入口路由，监听 48987；前台运行以便日志直接进容器日志。
nginx -t -c /etc/nginx/nginx.conf
nginx -c /etc/nginx/nginx.conf -g 'daemon off;' &
NGINX_PID=$!
sleep 0.5
if ! kill -0 "$NGINX_PID" 2>/dev/null; then
  echo "nginx 启动失败" >&2
  exit 1
fi

# Go 网关：控制台（18080）与项目代理（18081）。
exec /usr/local/bin/gateway
