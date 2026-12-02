#!/bin/sh
set -eu

main() {
    CDPATH='' cd -- "$(dirname -- "$0")"
    service=teslamate-message-push

    if command -v flock >/dev/null 2>&1; then
        lock_path=$(git rev-parse --git-path update.lock)
        exec 9>"$lock_path"
        if ! flock -n 9; then
            printf '更新脚本正在运行，请等它完成。\n' >&2
            exit 1
        fi
    fi

    printf '拉取最新代码…\n'
    git pull --ff-only

    printf '构建镜像…\n'
    GOPROXY_DEFAULT=https://goproxy.cn docker compose build "$service"

    printf '启动服务并等待容器进入运行状态…\n'
    docker compose up -d --no-build --wait --wait-timeout 60 "$service"
    docker compose ps "$service"

    printf '更新完成，当前提交 %s\n' "$(git rev-parse --short HEAD)"
}

main
