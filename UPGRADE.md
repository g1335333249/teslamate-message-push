# 迁移到管理页

## 第一次更新

1. 保留旧容器、`usage-data` 卷和 `.env`。如果尚未启用管理页，请先设置 `ADMIN_PASSWORD`（至少 16 个字符），确认能通过可信网络和 HTTPS 访问 [管理页](README.md#自托管管理页)。
2. 在现有项目目录执行下面的命令。先拉取一次代码，确保执行的是含迁移逻辑的新版脚本。

   ```sh
   git pull --ff-only && ./update.sh
   ```

3. 脚本先构建，再短暂停服。首次迁移只读取旧容器中**已生效**的设置，`imported=28` 表示旧版 Compose 中的 28 个变量已识别，包括留空项。旧版本可能更少。旧事件白名单、关掉的提醒和各车容量都会转换到后台。连接、密码、密钥不写入偏好设置。
4. 在 `/admin/ → 功能设置` 核对各分组，特别是车辆提醒、免打扰、容量和电价。保存后的设置随数据卷保留。遇到其他页面已更新的提示，请刷新后重新编辑。
5. 确认运行和配置正常后，手动删除以下旧变量。只删这批变量不用重启。以后直接执行 `./update.sh`。

如果旧容器已删除、已用旧脚本重建，或直接运行了 `docker compose up`，脚本可能显示 `imported=0`。服务不会猜测旧值，请按原 `.env` 在后台补录。已有后台设置不会被旧变量覆盖。切勿用 `docker compose down -v` 清理服务数据。

## 可删除的 28 项

| 功能设置分组 | 旧环境变量 |
| --- | --- |
| 车辆提醒，逐项开关 | `EVENTS` |
| 车辆提醒，电量和停车 | `LOW_BATTERY_PERCENT`、`NAVIGATION_LOW_BATTERY_PERCENT`、`PARKING_ALERT_DELAY_MINUTES`、`PARKING_SUMMARY_MINUTES`、`GEOFENCE_NAMES` |
| 车辆提醒，充电和掉电 | `CHARGE_NOTIFY_LEVELS`、`CHARGE_UNPLUG_MINUTES`、`SENTRY_DRAIN_PERCENT`、`STANDBY_DRAIN_PERCENT`、`STANDBY_MIN_HOURS` |
| 推送与权限 | `FEISHU_COMMAND_HELP_ALIASES`、`NOTIFICATION_TTL_HOURS`、`QUIET_HOURS`、`QUIET_HOURS_BY_CAR`、`QUIET_MODE` |
| 能耗和费用 | `RANGE_ACHIEVEMENT_THRESHOLDS`、`BATTERY_NEW_KWH`、`SENTRY_BATTERY_KWH`、`ELECTRICITY_PRICE_PER_KWH`、`FUEL_L_PER_100KM`、`FUEL_PRICE_PER_L`、`HOME_CHARGE_GEOFENCE_IDS`、`HOME_CHARGE_TARIFF` |
| 地图与分享 | `TRIP_MAP_TTL_HOURS`、`TRIP_ENERGY_LOW_WH_KM`、`TRIP_ENERGY_HIGH_WH_KM` |
| 运维 | `HEALTH_ALERT_AFTER_MINUTES` |

保留 [部署环境变量](.env.example)。`CAR_IDS`、`FEISHU_COMMAND_CHAT_IDS` 和 `FEISHU_COMMAND_USER_IDS` 限定服务可访问的范围。后台权限只能在此范围内分配。`ADMIN_PASSWORD`、`HEALTH_LISTEN`、`REPORT_TIMEZONE`、MQTT、飞书和高德凭据、数据库连接串、地图服务地址和构建代理也仍然有效。

## 使用新功能

- **用车分析**。`查本轮` 从上次充电结束开始统计，包含电量、表显、GPS、行驶和停车用电。开启插枪推送后，有行驶记录时每个充电周期推送一次。`查用车分析`、`查旅程`、`查对比` 和 `查账本` 分别查询能耗分组及通勤、按停留时间合并的行程、同比和季度环比、已记费用。区间车速采用每段行程均速。续航和充电完成时间基于历史样本估算。
- **异常监测**。停车快速掉电、哨兵耗电异常、长期未休眠、胎压趋势、同路线异常、家充未启动、充电损耗异常、停车位移、行驶采集停滞均默认关闭。家充提醒需要家充围栏 ID 和围栏表读取权限。历史对比在样本充足后生效。GPS 漂移或采集间断可能引起误报。
- **数据中心和费用账本**。按车和日期查看日历、曲线、停车会话、能耗和充电明细。日历按出发日统计，账本按结束日统计，报表跨期仍按时长分摊。预算按所选年份保存。所有补录仅写本地卷，TeslaMate 记录的充电费用优先。金额只统计已记部分。可用 CSV 下载表格。标题栏可切换明暗主题。
- **足迹和分享**。管理页用 Leaflet 和 OpenStreetMap 展示最近 150 段轨迹，概览每段最多约 600 个点。城市按起终点地址统计。独立的交互地图仍支持高德。导出默认关闭，开启后可下载单次 GPX、KML 或 GeoJSON。隐私区域使用 WGS84 `纬度,经度,半径米`，多个用英文分号隔开。开启后，服务会隐藏精确地点、导航和静态路线图，交互地图和导出会剔除区域内采样点。不能撤回已发出的图片、缓存和已下载内容，邻近点仍可能暴露大致位置。可在「分享管理」撤销旧链接。
- **飞书指令**。在授权群 @应用机器人，可以问「昨天开了多少公里」「这个月充了多少钱」「最近30天哨兵耗了多少电」「2026年12月1日到12月15日用车总结」「上周去过哪些地方」或「哪一天耗电最多」。本地规则匹配，范围含首尾日期。月报和年度回顾图片默认关闭，需应用上传权限。快捷按钮默认关闭，需应用订阅 `card.action.trigger` 并发布，开启后发送「指令」查看。
- **分群和权限**。额外分群使用应用机器人，需加入目标群并拥有发消息权限。每行 `1/drive_end=oc_xxx` 或 `2/*=oc_yyy`，保留原 Webhook，匹配群额外收到车辆事件。目标群必须在群白名单内。避免把默认 Webhook 群重复设为目标。分车查询权限每行 `ou_xxx=1,2`，开启后未列用户不能查询。查询回复对整个群可见。
- **运维**。监控页展示本次进程的高德服务端调用、部分数据库查询耗时和最近 100 条管理操作。登录来源是直接连接的脱敏网段，使用反向代理时可能是代理网段。过期历史清理默认关闭，开启后按保留天数清理本地操作、投递历史、停车会话和异常趋势，保留费用和设置。地图链接始终按有效期失效。断线补发默认关闭，启用后按车辆和事件开关从 PostgreSQL 补行程和充电结束摘要，受重试期限限制。版本提醒默认关闭，需要脚本构建的版本号和可公开访问的 GitHub 仓库，只检查 main 分支，不自动更新。

## 更新保护

默认将 `usage.db` 快照保存在服务卷的 `/data/backups/`，将 `.env` 备份保存在仓库的 `.git/teslamate-backups/`。备份含敏感数据，不会随日志清理自动删除，请限制访问并检查磁盘空间。没有旧容器时跳过迁移和备份。准备失败会尝试重启原容器。新容器启动检查失败时，默认尝试使用旧镜像重建，脚本仍以失败退出。回退只涉及镜像，代码、数据库和环境文件不会自动还原。请检查 `docker compose ps` 和 `docker compose logs --tail=100`。
