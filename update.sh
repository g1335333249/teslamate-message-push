#!/bin/sh
set -eu
umask 077
CDPATH='' cd -- "$(dirname -- "$0")"
service=teslamate-message-push
if [ "$#" -eq 0 ]; then
    if command -v flock >/dev/null 2>&1; then
        lock_path=$(git rev-parse --git-path update.lock)
        exec 9>"$lock_path"
        flock -n 9 || { echo '另一个更新正在运行。' >&2; exit 1; }
    fi
    echo '拉取最新代码…'
    git pull --ff-only
    exec ./update.sh --after-pull
fi
[ "$1" = --after-pull ] || exit 2
APP_REVISION=$(git rev-parse HEAD)
export APP_REVISION
old=$(docker compose ps -a -q "$service")
if [ -n "$old" ]; then
    old_image=$(docker inspect -f '{{.Image}}' "$old")
    image_tag=$(docker inspect -f '{{.Config.Image}}' "$old")
    running=$(docker inspect -f '{{.State.Running}}' "$old")
fi
echo '构建镜像…'
GOPROXY_DEFAULT=https://goproxy.cn docker compose build "$service"
stage=built
rollback=$(mktemp "$(git rev-parse --git-path update-XXXXXX)")
finish() {
    result=$?
    trap - EXIT HUP INT TERM
    set +e
    if [ "$result" -ne 0 ] && [ -n "$old" ]; then
        if [ "$stage" = preparing ]; then
            echo '迁移未完成，恢复原镜像。' >&2
            docker image tag "$old_image" "$image_tag"
            if [ "$running" = true ]; then docker start "$old"; fi
        elif [ "$stage" = starting ] && grep -q 'rollback=true' "$rollback"; then
            echo '启动检查失败，尝试回退镜像。请检查服务日志。' >&2
            if docker image tag "$old_image" "$image_tag"; then
                if grep -q '^services:' "$rollback"; then
                    set -- -f compose.yaml
                    if [ -f compose.override.yaml ]; then set -- "$@" -f compose.override.yaml; fi
                    docker compose "$@" -f "$rollback" up -d --no-build --force-recreate "$service"
                else
                    docker compose up -d --no-build --force-recreate "$service"
                fi
            fi
        fi
    fi
    rm -f "$rollback"
    exit "$result"
}
trap finish EXIT
trap 'exit 1' HUP INT TERM
if [ -n "$old" ]; then
    echo '检查本地设置并准备升级…'
    stage=preparing
    docker compose stop "$service"
    docker inspect -f '{{json .Config.Env}}' "$old" |
        docker compose run --rm --no-deps -T "$service" --prepare-update >"$rollback"
    grep -q '^# backup=' "$rollback"
    head -n 1 "$rollback"
    if grep -q 'backup=true' "$rollback" && [ -f .env ]; then
        backups=$(git rev-parse --git-path teslamate-backups)
        mkdir -p "$backups"
        cat .env >"$backups/$(date -u +%Y%m%d-%H%M%S)-$$.env"
    fi
fi
stage=starting
echo '启动服务并等待健康检查…'
docker compose up -d --no-build --wait --wait-timeout 60 "$service"
stage=ready
docker compose ps "$service"
printf '更新完成，当前提交 %s\n' "$(git rev-parse --short HEAD)"
