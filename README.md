# TeslaMate 消息推送

订阅现有 TeslaMate 的 MQTT 数据，向飞书群发送中文车辆通知。行程卡片展示起点和能耗路线，停车时可以提醒哨兵开启期间的掉电。配置只读 PostgreSQL 连接后，可按时发送每日、每周、每月和年度用车总结。

| 事件配置值 | 触发条件 |
| --- | --- |
| `drive_start` | 车辆进入行驶状态，发送开始时间、表显续航和起点地图 |
| `drive_end` | 车辆离开行驶状态，发送起止时间、分色轨迹、里程、耗电与表显续航变化、平均时速和最高时速 |
| `charge_start` | 车辆进入充电状态，发送开始时间、电量和表显续航 |
| `charge_end` | 充电结束时发送起止时间、电量和表显续航变化、目标电量、充入电量与用时 |
| `charge_interrupted` | 充电中出现无供电，或停止充电时已知电量仍低于目标值，展示开始、中断时间和表显续航变化 |
| `charge_level` | 充电跨过设定电量时提醒。默认关闭，可配置 `CHARGE_NOTIFY_LEVELS` |
| `unplug_reminder` | 充电完成但仍插枪，延时提醒一次。默认关闭，可配置 `CHARGE_UNPLUG_MINUTES` |
| `parking_summary` | 连续停车达到 `PARKING_SUMMARY_MINUTES`（默认 60 分钟）后，下次行驶时发送停车总结 |
| `charge_power_drop` | 充电功率持续降到本次观测参考功率的一半或以下，符合条件时每次充电提醒一次 |
| `low_battery` | 电量从阈值以上降到阈值或以下，默认 20% |
| `navigation_low_battery` | 行驶时，车机预计到达电量达到或低于阈值，每次设置目的地提醒一次 |
| `update_available` | 软件更新可用，下载或安装进度跨过 50% 和 100% 时提醒 |
| `logger_health` | TeslaMate 上报车辆采集异常或恢复时提醒 |
| `sentry_energy` | 停车且开启哨兵期间，电量每累计下降到提醒阈值 |
| `standby_drain` | 哨兵关闭期间连续观测到停车至少 6 小时，电量累计下降至少 4% 时提醒一次 |
| `parking_safety` | 停车后默认等待 5 分钟，提醒仍未上锁或未关的车门、车窗和前后备厢 |
| `tire_pressure` | 车辆新上报胎压告警时显示对应车轮与最近读数 |
| `geofence` | 到达或离开 `GEOFENCE_NAMES` 中指定的 TeslaMate 地理围栏 |

停车安全提醒在同一次停车期间最多发送一次。车辆上报有人在车内时暂停计时，人员离开后重新计时。同一车轮的胎压异常在恢复后可以再次触发，短时间内多个车轮的告警合并为一张卡片。

充电中断使用橙色卡片，替代同一次充电的常规结束卡片。车辆已上报完成、已达到目标、已拔枪或正在等待下一次预约充电时，按常规结束处理。手动停止和车辆设置导致的停止也可能低于目标值，卡片显示车辆上报的状态。配置 `TESLAMATE_DATABASE_URL` 后，充电小结优先使用匹配的 TeslaMate 记录，数据库暂时不可用时使用 MQTT 观测数据。[TeslaMate MQTT 主题](https://docs.teslamate.org/docs/integrations/mqtt/)

充电降功率提醒要求参考功率至少 6 kW、下调持续至少 3 分钟并有后续充电读数、电量不高于 75% 且距离目标至少 10%。降功率也可能来自车辆调节或充电桩限流。导航提醒使用车机上报的预计到达电量，与高德地图配置无关。阈值默认 10%，可设置 `NAVIGATION_LOW_BATTERY_PERCENT=15` 调整，设为 `0` 关闭。若使用了 `EVENTS` 白名单，加入对应事件名称即可启用。

行程和充电时间按 `REPORT_TIMEZONE` 显示到秒，默认北京时间。哨兵耗电、停车异常掉电和用车总结按实际记录显示表显续航变化。升级前保存的停车掉电记录仍计入电量统计，日报、周报和月报会注明续航变化的覆盖范围。

地点提醒按需启用。在 TeslaMate 中创建地理围栏，再在 `.env` 填写 `GEOFENCE_NAMES=家,公司`，名称需和 TeslaMate 中一致。如果已经设置了 `EVENTS`，同时在列表里加入 `geofence`。首次收到的围栏名称用于建立位置基线。

## 通知优先级和免打扰

设置 `QUIET_HOURS=23:00-07:00` 可以在指定时段减少常规推送。时段使用 `REPORT_TIMEZONE`，支持跨午夜。用 `QUIET_HOURS_BY_CAR=1=22:00-08:00,2=off` 可以为车辆覆盖全局时段或关闭免打扰。

车辆采集异常及恢复、车未锁、胎压异常、充电中断、低电量、导航到达电量偏低、哨兵及其他异常停车掉电照常发送。常规通知默认计入早上 10:00 的日报摘要，设置 `QUIET_MODE=mute` 可以直接静默。摘要按车辆和事件类型计数。单独使用 MQTT 时，服务也可发送独立的每日消息摘要。

## Docker Compose 部署

1. 在目标飞书群的设置中打开「群机器人」，添加「自定义机器人」并复制 Webhook。启用签名校验后，将密钥一并写入本地配置。如果设置了关键词，可使用所有消息均包含的 `TeslaMate`。[飞书自定义机器人使用指南](https://open.feishu.cn/document/client-docs/bot-v3/add-custom-bot?lang=zh-CN)
2. 在本目录运行 `cp .env.example .env`，填写 `FEISHU_WEBHOOK_URL` 和可选的 `FEISHU_WEBHOOK_SECRET`。
3. 确认 `TESLAMATE_NETWORK` 是现有 Mosquitto 容器所在的 Docker 网络。可以运行 `docker inspect --format '{{range $name, $config := .NetworkSettings.Networks}}{{println $name}}{{end}}' <Mosquitto 容器名>` 查看。示例使用 `teslamate_default` 和 `tcp://mosquitto:1883`，如果你的网络名、服务名或端口不同，在 `.env` 中更新。
4. 启动服务，并在目标群确认收到测试消息。

```sh
docker compose up -d --build
docker compose run --rm teslamate-message-push --test-feishu
docker compose logs -f teslamate-message-push
```

如果构建在 `go mod download` 阶段访问 `proxy.golang.org` 超时，可在 `.env` 设置 `GOPROXY=https://goproxy.cn`，然后重新运行 `docker compose up -d --build`。也可以单次执行 `GOPROXY=https://goproxy.cn docker compose up -d --build`。该变量只用于镜像构建。[Go 模块代理说明](https://go.dev/ref/mod#environment-variables)

## 更新服务

首次执行 `git pull --ff-only` 下载更新脚本。以后在项目目录执行：

```sh
./update.sh
```

脚本拉取当前分支的上游更新，构建镜像，启动推送容器并显示状态。拉取或构建失败时会停止，已有容器可继续运行。脚本沿用现有 `.env` 和 `usage-data` 卷。

脚本构建时默认从 `https://goproxy.cn` 下载 Go 模块。要换源，可在 `.env` 中设置 `GOPROXY`，或使用 `GOPROXY=镜像地址 ./update.sh` 单次指定。直接执行 `docker compose build` 时默认使用 Go 官方代理。

## 启用行程地图

1. 在与目标飞书群相同的租户创建自建应用，开通应用身份的「获取与上传图片或文件资源」权限（`im:resource`），并发布应用。在 `.env` 设置 `FEISHU_APP_ID` 和 `FEISHU_APP_SECRET`。群消息仍通过原有 Webhook 发送。[飞书图片上传接口](https://open.feishu.cn/document/server-docs/im-v1/image/create)
2. 执行 `docker compose up -d --build` 应用配置，再运行下列命令。飞书群应收到一张演示卡片，模拟路线前 30% 为红色，后 70% 为绿色。

   ```sh
   docker compose run --rm teslamate-message-push --test-trip-card
   ```

开始卡片显示起点 A，结束卡片显示实际收到的 GPS 轨迹及终点 B。服务在状态转换后等待两秒接收可能晚到的定位。配置 PostgreSQL 后，行程尚未入库时再间隔 1 秒、2 秒重查，尽量补全读数和缺失轨迹。查询失败时使用已采集的 MQTT 数据。充电开始卡片等待约 3 秒接收电压、电流和功率，保留原始开始时间。图片权限未配置或上传失败时，行程卡片仍可查看已知的起终点链接。

行程结束卡片按功率采样估算动能回收量和占放电量的比例，功率覆盖不足 90% 或轨迹不完整时省略。静止时长来自相邻低速采样。设置 `ELECTRICITY_PRICE_PER_KWH` 可估算行驶电费。数据库记录充足时，显示相对过去 30 天的能耗变化，并按同向起终点围栏或地址匹配过去 90 天最近 12 次行程，对比耗时、能耗与续航达成率。

行程结束卡片按起终点电量差显示耗电，例如电量从 82% 到 77% 时显示「下降5%」，并展示 TeslaMate 的额定续航读数及变化量。已连接 PostgreSQL 时优先采用匹配的已完成行程。实时数据来自 MQTT，平均时速用里程表增量除以行程时长，最高时速显示本次观测峰值。里程表数据缺失时，可用完整 GPS 轨迹估算平均时速。缺失指标会标注「暂无数据」。[TeslaMate MQTT 主题](https://docs.teslamate.org/docs/integrations/mqtt/)

行程结束卡片和「最近行程」的每条记录都以该行程的 GPS 里程除以表显续航缩减量计算续航达成率，保留两位小数，例如 `80.35%`。表显续航缩减不足 0.1 km、持平、增加或缺读数，以及 GPS 轨迹不完整时，卡片会说明不能计算的原因。起终点时间容差按采样间隔和行程时长调整，最少 6 秒、最多 30 秒。默认以 70%、80%、90%、100% 分档。行程结束和最近行程在有记录时还会展示车内外平均温度及累计爬升和下降。

路线按行程经过时间等分为十段。服务对 MQTT 电池功率积分，计入回收电量，再按观测到的 GPS 距离估算每段净能耗。图例的上限按本次行程的峰值向上取整到 50 Wh/km，高耗能区间用逐步加深的颜色区分。例如峰值 418 Wh/km 时图例到 450，峰值 250 Wh/km 时图例到 250。灰色表示功率或里程数据不足。断线、定位间隔超过 90 秒或明显的定位跳点会在路线中留下断点。[TeslaMate MQTT 主题](https://docs.teslamate.org/docs/integrations/mqtt/)

地图按整条轨迹的范围取景，短行程自动放大，比例尺随取景范围调整。要显示国内道路底图并解析地点，可以在高德开放平台申请 **Web 服务 API** Key，在 `.env` 设置 `AMAP_WEB_API_KEY` 后执行 `./update.sh`。服务将 GPS 坐标在本地转换为高德坐标，只向高德请求底图中心和需要解析的起终点，能耗分色轨迹在本机绘制。可用 `--test-trip-card` 预览当前底图配置。[高德静态地图](https://lbs.amap.com/api/webservice/guide/api/staticmaps/) · [高德逆地理编码](https://lbs.amap.com/api/webservice/guide/api/georegeo/)

也支持兼容 WGS84 / Web Mercator 的 256 像素 PNG 或 JPEG XYZ 瓦片服务，例如 `TRIP_MAP_TILE_URL=http://tiles:8080/{z}/{x}/{y}.png`，并填写服务要求的 `TRIP_MAP_ATTRIBUTION`。瓦片原生缩放级别默认最高 19，服务商有其他限制时可设置 `TRIP_MAP_TILE_MAX_ZOOM`。配置两种服务时，国内行程优先使用高德底图，随后尝试已配置的瓦片。底图暂不可用时仍会显示 GPS 路线和起终点链接。

### 打开交互地图

自动推送和「最近行程」可附上「打开交互地图」按钮。网页支持拖动和缩放，保留实际 GPS 轨迹、起终点和能耗分色。开始卡片和结束卡片使用同一个链接。行驶时页面约每 2 秒读取一次 TeslaMate 已上报的定位，显示起点、已驶路线和最新位置。停车后，同一个链接显示本次已记录的完整路线与终点。

实时页面增量读取新定位点，切换全程、跟随车辆或手动拖动视角。导航剩余路线仍由高德规划，持续偏离路线时会尝试重新规划。停车后可从卡片直接打开详情、回放和已有路线对比。页面支持暂停、倍速、拖动进度、点击曲线定位，标记连续静止至少 2 分钟的地点。可切换能耗、速度、海拔着色和功率、速度、能耗、海拔、电量、续航曲线，负功率表示回收。数据缺失时部分选项不可用。升级前已保存的链接沿用原到期时间，旧快照没有新增的采样数据时可用「查行程」重新生成。

行驶时，地图也会显示最近上报的时速。车机设有导航时，地图显示导航目的地、剩余距离、预计剩余时间和预计到达电量。配置 `AMAP_WEB_API_KEY` 后，服务使用高德驾车路径规划绘制到目的地的蓝色虚线，并随车辆移动缩短或重新规划。高德使用车辆当前坐标和目的地坐标计算道路线路，车机上报的各项预计数据仍直接显示在地图上。车机取消导航或行程结束后，地图隐藏导航信息和虚线。[TeslaMate 导航数据](https://docs.teslamate.org/docs/integrations/mqtt/#active_route-payload-examples) · [高德驾车路径规划](https://lbs.amap.com/api/webservice/guide/api/newroute)

配置 `TESLAMATE_DATABASE_URL` 后，旧链接或服务重启导致追踪中断的链接，可在找到唯一匹配的 TeslaMate 行程时从数据库补齐轨迹。缺少车辆 ID 的旧链接只在单车数据库中尝试补齐，并核对开始时间和起点。

如果自定义了 `EVENTS`，请包含 `drive_start` 以接收行程开始卡片。

在 `.env` 设置飞书使用者的设备能访问的地址。如果反向代理在同一个 Docker 网络，可按下例配置并将该地址下的 `/trip-maps/` 转发给 `teslamate-message-push:8090`，保留请求路径。执行 `./update.sh` 后重新查询最近行程，或等待下一条行程通知。

```dotenv
TRIP_MAP_PUBLIC_URL=https://maps.example.com
HEALTH_LISTEN=0.0.0.0:8090
```

如果反向代理运行在 Docker 宿主机，可在现有 `compose.override.yaml` 中为服务加上 `ports: ["127.0.0.1:8090:8090"]`，再将 `/trip-maps/` 转发至 `127.0.0.1:8090`。关闭代理对该路径的访问日志可以避免记录私密地图链接。

如需在网页上使用高德交互底图，在高德开放平台创建 **Web 端（JS API）** Key，将地图域名加入该 Key 的白名单，并配置以下两项。服务通过现有 `/trip-maps/` 路径处理高德安全密钥。[高德 JS API 申请指南](https://lbs.amap.com/api/javascript-api-v2/prerequisites) · [高德 JS API 安全密钥](https://lbs.amap.com/api/javascript-api-v2/guide/abc/jscode)

```dotenv
AMAP_JS_API_KEY=你的Web端JSAPIKey
AMAP_JS_SECURITY_CODE=你的JSAPI安全密钥
```

未启用高德交互底图或高德加载失败时，网页使用配置的 XYZ 底图，默认使用 OpenStreetMap。每条行程通过默认有效期 7 天的独立链接访问，持有链接的访客可查看行驶位置与轨迹。已保存的路线在容器重启后仍可访问，重启会中断当时进行中的实时追踪。[OpenStreetMap 瓦片服务](https://operations.osmfoundation.org/policies/tiles/)

历史行程的交互地图每次打开时使用服务当前的底图配置。链接仍在有效期内即可直接重开。中国大陆行程如果回退到备用底图，地图标题下方会显示高德配置或加载状态。

## 用车总结与哨兵耗电

用车总结使用现有群 Webhook 发送卡片。给服务一个可访问 TeslaMate PostgreSQL 的只读角色，在 `.env` 设置 `TESLAMATE_DATABASE_URL`，再运行 `docker compose up -d --build`。同一 Docker 网络里的示例连接串为 `postgres://teslamate_report:密码@database:5432/teslamate?sslmode=disable`。将主机名和数据库名替换为现有部署的值，连接串中的密码需要做 URL 编码。通过远程网络连接时，使用适用于数据库的 TLS 配置。

可在 TeslaMate 数据库中由管理员为已有登录角色授予以下读取权限。

```sql
GRANT CONNECT ON DATABASE teslamate TO teslamate_report;
GRANT USAGE ON SCHEMA public TO teslamate_report;
GRANT SELECT ON TABLE public.cars, public.settings, public.drives, public.positions,
  public.charging_processes, public.charges TO teslamate_report;
```

| 总结 | 发送时间 | 统计区间（包含起点，不包含终点） |
| --- | --- | --- |
| 每日 | 每天 10:00 | 前一天 10:00 ～ 当天 10:00 |
| 每周 | 周一 10:00 | 上周一 00:00 ～ 本周一 00:00 |
| 每月 | 每月 1 日 10:00 | 上月 1 日 00:00 ～ 本月 1 日 00:00 |
| 每年 | 1 月 1 日 10:00 | 上年 1 月 1 日 00:00 ～ 本年 1 月 1 日 00:00 |

默认使用 `Asia/Shanghai`，可通过 `REPORT_TIMEZONE` 更改。各周期独立调度，同一天到期时都会发送。卡片按车辆报告行驶里程、时长、行程数、估算净耗电、平均能耗、充电次数、充入电量和已观测到的哨兵停车掉电。净耗电沿用 TeslaMate 按续航差和车辆效率计算的口径。跨边界的行程和充电按重叠时长分摊，仍进行中的记录只采用当时数据库已有的样本。[TeslaMate 行程面板](https://github.com/teslamate-org/teslamate/blob/main/grafana/dashboards/drives.json)

四种总结都附电池概况。卡片显示周期内首次和末次仪表电量、观测最低与最高电量、末次可用电量、表显续航及其变化，并注明采样时间。估算可用容量使用截至期末 90 天内最近最多 10 次有效充电，单次充入至少 14 kWh，末次可用电量至少 20%，并有额定续航及车辆效率。至少有 3 次有效充电才展示估算。容量随温度和采样变化，卡片同时显示样本数。[TeslaMate 电池健康面板](https://github.com/teslamate-org/teslamate/blob/main/grafana/dashboards/battery-health.json)

续航达成率采用有效行程的 GPS 总里程除以同一批行程的表显续航总缩减量，注明覆盖段数。已结束的跨期行程按时间比例分摊。周报、月报和年报用柱形字符显示里程和能耗趋势。常走路线按起终点名称和方向分组，至少有两次完整行程才对比首次与最近一次的用时、耗电和达成率。年报还列出最长行程及最常到达地点。地点统计需要有围栏或地址记录及对应读权限。

估算满电表显与可用容量使用相同样本，并分别与之前 90 天的有效样本对比。容量估值受温度、标定与采样影响，不能用于判定真实电池健康度。

`查电池` 和所有周期总结都按车选择基准。已有 `BATTERY_NEW_KWH` 的车辆沿用手动值。留空时优先读取 [TeslaMate 车辆设置](https://github.com/teslamate-org/teslamate/pull/6059) 中保存的 `car_settings.usable_kwh_new`。此值由用户填写。仅在当前数据库已有此列、设置过该值且希望读取它时，才需要给报表账号额外的读取权限。

```sql
GRANT SELECT (id, usable_kwh_new) ON TABLE public.car_settings TO teslamate_report;
```

版本较旧、未填写或无权限时，服务从最近 90 天之前最早的 3～10 次有效充电中取估算容量的中位数，显示相对「早期观测基准」的容量变化。该基准可能晚于提车时间，不能代表出厂容量。早期记录不足 3 次时不显示变化率。

周报、月报和年报对比上一完整周期的里程、平均能耗和已记录的哨兵停车掉电。缺少哨兵掉电记录时卡片标明缺少记录。已有充电费用时显示记账金额与覆盖次数，费用和里程均完整时显示本期充电费用除以本期行驶里程得到的每百公里费用。金额沿用 TeslaMate 中记录的币种。

周报、月报和年报按家充、超充和其他三类显示已结束的充电次数、充入电量、记账费用、已记费用占比和单位电量价格。填写 `HOME_CHARGE_GEOFENCE_IDS=5,8` 可指定家充围栏 ID，ID 可在 TeslaMate 的围栏编辑地址中查看。超充根据 TeslaMate 充电记录识别。均价按同时记录费用和电量的会话计算，取用电量与充入电量中的较大值作为计价电量。两种电量均记录且用电量不低于充入电量时，另外显示估算差值与覆盖次数。[TeslaMate 充电面板](https://github.com/teslamate-org/teslamate/blob/main/grafana/dashboards/charges.json)

配置 `HOME_CHARGE_GEOFENCE_IDS` 后，可再设 `HOME_CHARGE_TARIFF=00:00=0.31,08:00=0.65,22:00=0.31`。按报告时区从 00:00 起递增填写每度电价。仅对未记录费用、充电增量采样足够的家充估算，按相邻采样间的能量增量分摊各时段，用电量可用且不低于充入量时按用电量折算。跨报告边界的会话按重叠时长分摊。估算和实际记账分开列出。充电结束和最近充电卡片按可用采样展示功率曲线、峰值、每 20% 电量区间的平均功率，以及观测到 10% 至 80% 的耗时。

可以用群 Webhook 发送一张演示总结卡片，预览分栏和指标排版。演示使用模拟数据，无需 PostgreSQL 连接，也不会计入定时发送记录。

```sh
docker compose run --rm teslamate-message-push --test-report-card
```

停车总结显示停车地点、观测时长、哨兵开启时长、开关哨兵两段的掉电、总电量及续航变化。有 `SENTRY_BATTERY_KWH` 或手动 `BATTERY_NEW_KWH` 时估算耗电，配置电价后同时估算费用。充电会结束本次停车观测。断线前的观测保存至本地卷，30 分钟内重连且停车模式、电量与记录一致时恢复提醒进度，断线期间的掉电不计入统计。

哨兵提醒默认每累计下降 2% 触发一次，同一停车期间回升后再次跌到已记录电量时不会重复计入。设置 `SENTRY_DRAIN_PERCENT` 可修改阈值，填写 `SENTRY_BATTERY_KWH=1:60,2:75` 可按各车的可用容量同时显示估算 kWh。掉电可能包含其他停车用电。该数据从服务启用后按 MQTT 观察，连接中断和启用前的哨兵掉电不回填。[TeslaMate MQTT 主题](https://docs.teslamate.org/docs/integrations/mqtt/)

哨兵关闭期间的停车掉电单独记录，默认观测至少 6 小时且累计下降至少 4% 后推送一次。同一次观测即使继续掉电，也只发一次提醒，已观测到的掉电继续计入总结。可通过 `STANDBY_MIN_HOURS` 和 `STANDBY_DRAIN_PERCENT` 调整阈值。驾驶、充电、哨兵开启或 MQTT 断线会结束当前观测。

哨兵提醒卡片突出显示累计掉电、起算电量和最新电量。可以用模拟数据向飞书群发一张演示卡片。

```sh
docker compose run --rm teslamate-message-push --test-sentry-card
```

Compose 的 `usage-data` 卷保存停车掉电、免打扰摘要和飞书已确认的发送记录。暂时失败的报告会重试。停机期间错过推送时，服务恢复后每种周期最多补发最近一期未发送且已到期的报告。独立运行时，数据目录默认是 `./data`，可通过 `DATA_DIR` 修改。用车报告依赖 TeslaMate 的内部表结构，升级 TeslaMate 后请查看报告日志确认查询兼容。

## 飞书群内查询

在现有飞书自建应用中启用机器人，开通 `im:message.group_at_msg:readonly` 和 `im:message:send_as_bot`，把应用机器人加入要查询的群。在 `.env` 配置原有的 `FEISHU_APP_ID`、`FEISHU_APP_SECRET`，以及允许查询的群 ID，例如 `FEISHU_COMMAND_CHAT_IDS=oc_xxx,oc_yyy`。可以从飞书的群列表接口获取群 ID。[飞书交互机器人](https://open.feishu.cn/document/uAjLw4CM/ukzMukzMukzM/feishu-cards/quick-start) · [获取群列表](https://open.feishu.cn/document/server-docs/im-v1/chat/list)

如需进一步限制发起人，可设 `FEISHU_COMMAND_USER_IDS=ou_xxx,ou_yyy`，填写当前自建应用下允许查询的用户 open_id。群、用户和车辆限制同时生效。群内回复仍对全群可见，持有未过期地图链接的人仍可查看轨迹。

在飞书开放平台选择使用长连接订阅「接收消息」事件 `im.message.receive_v1`。保存前先运行已配置的服务建立长连接，再发布应用的新版本。容器需要能主动连接飞书，长连接不需要发布端口。应用已发布后，在指定群 @应用机器人并发送以下任一命令。

- `指令` 或 `查指令` 显示支持的查询指令和用法。可用 `FEISHU_COMMAND_HELP_ALIASES=帮助,菜单,help` 增加触发词。
- `查车况` 查看电量、表显续航、门窗、上锁、哨兵、插枪、胎压、温度、里程和软件版本。门窗分项依赖车辆上报，左右标注按左舵车。
- `查位置` 查看最近位置、已观测的停车时长和导航到车辆的入口。允许查询的群成员可看到车辆位置，请留意群成员范围。
- `查胎压` 查看四轮胎压和车辆上报的警告。
- `查哨兵` 查看哨兵状态、本次连续观测时长、累计掉电及每小时掉电速度。
- `实时行程` 查看进行中的行程里程、最近车速、能耗和导航信息。配置交互地图后可打开同一条实时轨迹。
- `查充电` 查询充电或插枪状态、最近电量、充电上限和功率。同时显示已收到的电压、电流、充入量和预计完成或预约时间。车辆离线或 MQTT 中断后暂停预计完成时间展示。
- `最近行程` 查询最近 3 次已结束的行程。每条展示开始和结束时间、耗时、行驶里程、平均速度、估算净耗电和平均能耗，并附历史 GPS 路线图及起终点地图链接。配置了行程底图时，历史路线也显示道路。功率读数充足的路段按能耗分色。
- `最近充电` 查看最近 3 次已结束的充电，包含地点、时间、充入量、电量及续航变化、效率、损耗和费用。缺失数据不会按零计算。
- `查电池` 查看近 30 天电量及近 90 天的容量和满电表显估算。
- `查能耗` 对比含今天在内的近 7 天和近 30 天，趋势图仅使用已结束行程。
- `今日总结`、`昨日总结` 按本地自然日统计，`本周总结`、`本月总结`、`年度总结` 分别从周一、当月 1 日、当年 1 月 1 日零点算到查询时。手动查询不改变定时报告或免打扰摘要。
- `本月电费`、`查本年电费` 查询本月或本年至今已结束的充电费用与分类明细。
- `查电池健康` 查看估算容量、可用的新车基准、损失、累计充入量、等效循环和快充电量占比。近 12 个月每月需至少 3 次有效充电。等效循环按记录期内累计充入电量除以参考容量计算，历史样本基准不代表出厂容量。
- `查续航` 用当前电量、容量和近 30 天平均能耗估算剩余里程。`查充电记录` 显示最近三次充电功率分析。
- `查通勤` 比较近 90 天常走同向路线，按两小时划分出发时段。`查排行榜` 查看最远行程、最低能耗、最高达成率和常用充电地点。
- `查历史 2026-12-01` 按报告时区查询自然日汇总。`查行程 2026-12-01` 看当天出发且已结束的行程，每页最多 8 段，可发送 `查行程 2026-12-01 第2页 #1`。
- `查停车` 查看本次停车耗电。`查服务`、`查配置` 查看依赖和车辆通知状态、启用的事件与阈值，不显示密钥。

车辆查询指令后可加车辆 ID，例如 `查车况 1`。查询范围沿用 `CAR_IDS`。历史命令复用现有的 PostgreSQL 只读权限。自动推送继续使用原有的群 Webhook。[飞书接收消息事件](https://open.feishu.cn/document/server-docs/im-v1/message/events/receive)

实时查询与历史查询分开处理。最近行程最多同时生成两张地图，保留最近 64 张成功上传的图片引用，最多缓存 30 分钟。历史路线图片复用飞书自建应用的 `im:resource` 图片上传权限。起终点优先显示 TeslaMate 记录的围栏名或地址，缺少时可用高德逆地理编码补齐。若数据库角色也需要读取 TeslaMate 记录的地点，可额外授予以下只读权限。地点暂时无法识别时，卡片仍保留起终点地图按钮。

```sql
GRANT SELECT ON TABLE public.geofences, public.addresses TO teslamate_report;
```

## 自托管管理页

管理页和地图共用 `HEALTH_LISTEN`，无需另建服务。管理页默认关闭。设置 `ADMIN_PASSWORD` 后，从 `/admin/` 登录。管理密码授予当前服务范围内所有车辆的查看权和车辆事件重发权，由运维人员单独保管。后台会话有效期 8 小时，服务重启后重新登录。

1. 用 `openssl rand -hex 24` 生成随机密码，写入服务器的 `.env`，不要提交。沿用已工作的地图端口，例如 `HEALTH_LISTEN=0.0.0.0:17893`。若 Nginx 在宿主机且已能访问 `127.0.0.1:17893/healthz`，直接复用原端口映射。否则，在 `compose.override.yaml` 对应服务下增加 `ports: ["127.0.0.1:17893:17893"]`。
2. 在项目目录执行 `./update.sh`。只改配置时可运行 `docker compose up -d` 重建容器。
3. 推荐在独立的 HTTPS 管理域名下配置以下 Nginx 规则，限制为可信网络访问。保留原来的地图代理。`proxy_pass` 末尾不加斜杠，保留完整路径。

```nginx
location ^~ /admin/ {
    proxy_pass http://127.0.0.1:17893;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_read_timeout 40s;
    proxy_cache off;
    access_log off;
}
```

登录后可查看每 10 秒刷新的车辆概览、七日里程与哨兵掉电趋势、历史行程与地图、电池、充电、停车、车辆通知投递记录和服务状态。历史分析依赖 `TESLAMATE_DATABASE_URL`，交互地图依赖 `TRIP_MAP_PUBLIC_URL`。卡片预览在浏览器模拟排版，无需飞书图片上传权限。点击「立即重试」并确认会将失败车辆通知重新加入发送队列。

## 服务健康检查

MQTT 连接、TeslaMate 只读数据库探测或报告投递持续失败时，默认超过 5 分钟会发故障卡片。已确认投递的告警只发一次，恢复时另发卡片。可用 `HEALTH_FEISHU_WEBHOOK_URL` 和 `HEALTH_FEISHU_WEBHOOK_SECRET` 指定独立的告警机器人，使主推送 Webhook 故障时仍能报告问题。

Compose 的容器健康检查探测 `/healthz`，可通过 Docker 容器状态做外部监控。`/readyz` 还检查受监控的依赖和报告投递状态。默认健康端口只监听容器的环回地址。若外部监控与服务共享 Docker 网络，可设置 `HEALTH_LISTEN=0.0.0.0:8090`，让监控请求容器的健康端口。容器退出时，由外部监控负责发送通知。

## 可选配置

| 变量 | 说明 |
| --- | --- |
| `MQTT_BROKER` | `tcp://主机:端口` 或 `ssl://主机:端口`。直接运行时默认 `tcp://localhost:1883`。 |
| `MQTT_USERNAME`、`MQTT_PASSWORD` | Broker 凭据。 |
| `MQTT_CLIENT_ID` | MQTT 客户端 ID。留空时自动生成。 |
| `MQTT_NAMESPACE` | 如果 TeslaMate 配置了 MQTT 命名空间，填入相同值。 |
| `CAR_IDS` | 逗号分隔的 TeslaMate 车辆 ID，例如 `1,2`。留空时监听全部车辆。 |
| `EVENTS` | 逗号分隔的事件配置值，例如 `drive_end,charge_end,charge_interrupted,low_battery`。留空时启用常规和安全提醒。地点提醒还需要 `GEOFENCE_NAMES`。 |
| `LOW_BATTERY_PERCENT` | 低电量阈值，范围 `1` 到 `99`。 |
| `NAVIGATION_LOW_BATTERY_PERCENT` | 导航预计到达电量阈值，默认 `10`，范围 `0` 到 `99`，设为 `0` 关闭。 |
| `PARKING_ALERT_DELAY_MINUTES` | 停车安全提醒的等待时间，默认 `5` 分钟，范围 `1` 到 `120`。 |
| `GEOFENCE_NAMES` | 逗号分隔的 TeslaMate 围栏名称，例如 `家,公司`。留空时关闭地点提醒。 |
| `HOME_CHARGE_GEOFENCE_IDS` | 逗号分隔的家充围栏数字 ID。留空时按超充和其他统计。 |
| `QUIET_HOURS`、`QUIET_HOURS_BY_CAR` | 全局免打扰时段和分车覆盖，例如 `23:00-07:00`、`1=22:00-08:00,2=off`。留空时关闭。 |
| `QUIET_MODE` | 默认 `digest`，并入每日摘要。用 `mute` 直接静默常规通知。 |
| `ADMIN_PASSWORD` | 管理页密码，至少 16 个字符。留空关闭。 |
| `FEISHU_COMMAND_USER_IDS` | 可发起指令的用户 open_id，逗号分隔。留空仅检查群白名单和车辆范围。 |
| `NOTIFICATION_TTL_HOURS` | 车辆事件自动重试期限，默认 24 小时，范围 1–720。 |
| `TRIP_MAP_TTL_HOURS` | 新地图链接有效期，默认 168 小时，范围 1–720。 |
| `PARKING_SUMMARY_MINUTES` | 停车总结最短时长，默认 60 分钟，0 关闭，最长 10080 分钟。 |
| `CHARGE_NOTIFY_LEVELS` | 充电跨过指定电量时提醒，例如 `80,90,100`。留空关闭。 |
| `CHARGE_UNPLUG_MINUTES` | 充电完成后仍插枪的提醒延时，默认 0 关闭，最长 1440 分钟。 |
| `HOME_CHARGE_TARIFF` | 家充分时电价，按本地时间升序。留空关闭。 |
| `FEISHU_COMMAND_CHAT_IDS` | 允许主动查询的群 ID，逗号分隔。留空时关闭群内查询。 |
| `FEISHU_COMMAND_HELP_ALIASES` | 指令列表的额外触发词，英文逗号分隔，例如 `帮助,菜单,help`。默认可发送 `指令` 或 `查指令`。 |
| `MQTT_POWER_UNIT` | 默认使用 TeslaMate 的 `kw`。如果数据源上报瓦特，设为 `w`。[TeslaMate MQTT 自动发现的功率单位](https://github.com/teslamate-org/teslamate/blob/main/elixir/lib/teslamate/mqtt/pubsub/home_assistant.ex) |
| `AMAP_WEB_API_KEY` | 可选，高德 Web 服务 API Key，启用国内道路底图与缺失地点的逆地理编码。 |
| `AMAP_JS_API_KEY` | 可选，高德 Web 端 JS API Key，启用网页的高德交互底图。 |
| `AMAP_JS_SECURITY_CODE` | 与 `AMAP_JS_API_KEY` 配套的安全密钥，由服务端使用。 |
| `TRIP_MAP_PUBLIC_URL` | 可选，飞书使用者可访问的交互地图服务基址，例如 `https://maps.example.com`。 |
| `TRIP_MAP_TILE_MAX_ZOOM` | XYZ 瓦片原生缩放级别上限，默认 `19`。短行程可在原生底图上继续放大。 |
| `TRIP_ENERGY_LOW_WH_KM`、`TRIP_ENERGY_HIGH_WH_KM` | 低、中、高能耗的基准分界值，默认分别为 `150`、`220` Wh/km。图例按行程峰值自动增加细分档位。 |
| `TESLAMATE_DATABASE_URL` | TeslaMate PostgreSQL 只读连接串。配置后启用日报、周报、月报和年报。 |
| `REPORT_TIMEZONE` | 用车报告和 Compose 容器应用日志的时区，默认 `Asia/Shanghai`。 |
| `RANGE_ACHIEVEMENT_THRESHOLDS` | 续航达成率四个递增整数分界，默认 `70,80,90,100`。 |
| `BATTERY_NEW_KWH` | 各车新车可用容量，例如 `1:60,2:75`。留空自动查询 TeslaMate，缺少新车基准时尝试比较早期记录。 |
| `ELECTRICITY_PRICE_PER_KWH` | 每 kWh 电价，例如 `0.60`。填写后在行程结束与用车总结按净耗电估算行驶电费。 |
| `FUEL_L_PER_100KM`、`FUEL_PRICE_PER_L` | 对比车辆的百公里油耗和每升油价。与电价一起配置才估算同里程油电费用差，请使用同一种货币。 |
| `SENTRY_DRAIN_PERCENT` | 哨兵开启期间停车掉电的通知阈值，默认 2%。 |
| `SENTRY_BATTERY_KWH` | 可选，按车辆 ID 配置可用电池容量，格式为 `1:60,2:75`。 |
| `STANDBY_MIN_HOURS`、`STANDBY_DRAIN_PERCENT` | 哨兵关闭时的停车掉电告警阈值，默认至少 `6` 小时且下降 `4%`。 |
| `HEALTH_ALERT_AFTER_MINUTES` | 持续故障告警的等待分钟数，默认 `5`，设为 `0` 关闭飞书告警。 |
| `HEALTH_LISTEN` | Compose 的健康端点监听地址，默认 `127.0.0.1:8090`。独立运行时留空表示关闭 HTTP 端点。 |
| `HEALTH_FEISHU_WEBHOOK_URL`、`HEALTH_FEISHU_WEBHOOK_SECRET` | 可选的故障告警机器人配置。留空时沿用主群 Webhook。 |

直接运行时，先将配置写入进程环境，再用 Go 1.24 或更新版本运行 `go run .`。通过 `go run . --test-feishu` 可仅测试飞书通道。

服务以 MQTT 初始读数和重连时收到的保留消息作为状态基线，以免启动或重连时重复提醒。MQTT 断线期间未采集到的事件无法补发。[TeslaMate MQTT 主题](https://docs.teslamate.org/docs/integrations/mqtt/)


### 车辆通知重试

车辆事件在发送前写入 `DATA_DIR/usage.db`，系统需要对该目录有写权限。保留 Compose 的 `usage-data` 卷即可跨重启补发。连接或限流等临时错误先快速重试，仍失败则记录最近错误、次数和下次尝试时间。补发从 30 秒开始，间隔翻倍，最多每小时一次，成功后删除队列内容。车辆事件到期停止自动重试，后台保留最近 500 个通知序号范围内的投递状态，过期记录保留重发所需的内容。手动重发会重置重试期限，保留原始时间。已过期的地图链接需通过历史查询重新生成。卡片标注原始记录时间。若飞书接收后回执丢失，可能重复收到同一条消息。

队列按 Webhook 隔离，换群后旧消息不会发到新群。补发会再次检查当前车辆和事件白名单。未发送的记录可能包含位置、轨迹和地图链接，请妥善保护数据卷。长期投递失败时请检查日志和可用磁盘空间。群内指令回复和健康告警独立处理。
