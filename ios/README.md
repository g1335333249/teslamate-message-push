# 行迹 · TeslaMate 管理端

iOS 和 iPadOS 17 及以上版本。SwiftUI 直接访问现有的 `/admin/` JSON 接口。无需为手机暴露 MQTT、PostgreSQL 或 Docker 端口，也无需增加服务端环境变量。

## 1.5 升级与体验

在服务器项目目录执行 `./update.sh` 后再安装 1.5.0。沿用原有数据库和后台账号，无新增必填环境变量。普通版和 Plus 版共用服务端。以下新开关在「我的 → 功能设置 → 移动端」或网页 Admin 管理。

| 开关 | 默认 | 使用说明 |
| --- | --- | --- |
| 行程地址缓存 | 关 | 将高德返回的起终点名称按车、行程和时间写入服务数据卷，90 天后不再读取，开启历史清理可删除过期条目。关闭后停止持久读写，已有内存缓存仍可用。隐私模式下不查询地点。 |
| 电池健康与充电分析 | 开 | 数据页的电池健康中心还需开启电池趋势图。充电曲线使用「充电明细功率曲线」。 |
| 停车照片、车位和计费 | 开 | 定位 → 停车助手。停车信息按车辆和停车开始时间保存在本机。仅点击测距时申请当前位置。 |
| 设备同步 | 关 | 「我的 → 设备同步」按车手动上传或恢复一份资料。服务器管理员可读，上传前先刷新版本。恢复覆盖本机对应资料并移除旧养护提醒，需自行重新保存需要提醒的计划。 |
| 后台更新实时活动 | 关 | 仅 Plus，需开启服务端 Apple 推送、配置 APNs、使用匹配签名、在手机开启 Apple 推送并手动开始当次实时活动。服务约每分钟尝试推送，离线不更新，系统可能延迟或限制频率。活动令牌最长登记 8 小时。 |

- 首页按行驶、充电、待机、休眠分别以 5、10、30、90 秒为目标间隔刷新，切回前台立即读取。预测续航需要近七天有能耗的可用里程至少 30 km，并填写车辆档案容量或查看截至今天的电池中心获得容量估算。今日数据按出发日统计已结束行程，首页最近行程回看 30 天。
- 行程列表按日分组，下滑加载。长按卡片可选择多段，合并仅在本机创建分组，统计当前筛选范围内已载入的成员。详情支持起终点别名、备注和关联支出。回放可切换标准、卫星、混合底图和着色方式，点选轨迹显示最近采样。停留标记要求连续低速至少 2 分钟。地图按原始 GPS、隐私断点和底图纠偏设置处理。
- 「数据 → 电池健康中心」显示样本数和估算基准。电量去向仅统计有记录的项目，停车部分按估算容量折算。高低电量统计排除超过 15 分钟的采样间隔。当前充电曲线按分钟读取未结束的充电记录，最多显示 480 个区间峰值。无有效样本时显示前台读数。账本可按经过分钟对比两条曲线，10% → 80% 耗时需实际观测到 10%。
- 充电站单价按所选时间内已记账记录计算，优先用电量，缺失则采用充入量。高于同站此前均价 25% 时在账本标注。停车计费按免费后整小时向上取整，可设单次封顶。免费结束前 5 分钟提醒是本机定时通知，提前离开或改变免费时间请取消或重设。
- 已完成的养护计划可转入账本，核对后保存。停车照片、非充电支出凭证只存本机，不随个人资料同步。卸载前请另行保留原图。持有成本按累计账本支出和手动估值计算，录入车贷本金可能与折旧重复。月预算为每月通用的本机设置，选择本月首日至今天可看外推值。
- Plus 行程或充电结束通知按车辆及事件时间匹配前后 5 分钟内最近一条记录，数据库写入延迟或多段行程过近可能影响匹配。实时活动推送使用 [Apple ActivityKit](https://developer.apple.com/documentation/activitykit/starting-and-updating-live-activities-with-activitykit-push-notifications)，仅发送车况摘要，不发送地址和地图链接。

## 基础配置

在服务器项目目录执行 `./update.sh`，然后安装新版 App。兼容原有 HTTPS 地址，不需要新增环境变量。旧版服务可继续查看基础车况和卡片。仅新后台支持原生行程、动态车况、月度统计和新版账本。升级前按惯例备份数据卷，已保存新版设置后不要直接用旧版本覆盖。

- 「我的 → 功能设置 → 移动端」可开关动态车况和行程详情、用车纪录、周期费用、入账提醒和 Apple 推送。后两项默认关闭。关闭周期记账时暂停执行，恢复后会补齐未入账的到期记录。停止指定规则会保留历史费用。
- 「我的 → 车辆档案与养护」设置车型、颜色、容量、保险和提醒。车库、档案与海报共用随 App 提供的 Model Y L 透明图片。修改车身颜色会同步更换三处图片，车型文字和轮毂尺寸仅用于记录。养护费用可在完成后核对入账。日期提醒需要本地通知权限，里程到期会在车库展示。胎压趋势需要在「异常监测」启用单轮胎压持续下降，只有一天数据时显示四轮采样点，两个采样日起显示趋势线。下拉可以刷新，后台采集仍按原有频率运行。停车位置以最后定位为准。
- 车辆档案、提醒、收藏、上次单价按服务器和车辆保存在本机。退出登录会清除凭证、离线快照和共享车况，保留上述个人设置及已安排的本地提醒。记住密码后，断网冷启动可查看最后同步的基础车况，离线缓存不含位置与轨迹。开启设备身份验证可保护 App。
- 行程优先使用 TeslaMate 的围栏名、道路门牌和完整地址。未开启隐私模式、已开启地图且配置了 `AMAP_WEB_API_KEY` 时，当前页缺地址的国内起终点会通过高德逆地理编码补齐。搜索包含数据库地点和服务内存中已解析的地点。没有可用地址时显示「地址暂不可用」。
- 「我的 → 外观与布局 → 中国大陆地图纠偏」控制原生地图显示。手机地区为中国大陆或时区为上海时默认开启。仅在绘制轨迹、导航、回放、足迹和停车点时将 GPS 坐标转换到 GCJ-02。范围判断在边界附近为近似值，使用海外底图或上游已经转换坐标时可关闭。该设置不会修改 TeslaMate 数据、里程、导出轨迹或网页地图。
- 原生地图使用 MapKit。行驶时打开首页，可显示实走路线和高德规划的虚线。需要已配置高德 Web 服务、车辆正在导航且有有效定位。规划路线可能与原车路线不同。隐私模式下不请求导航规划并隐藏实时位置和地址。历史线路按隐私区断开。详情页可创建带有效期的交互地图链接，用原有高德底图和回退逻辑。行程海报默认隐藏地点。
- 「数据」切换日周月年，比较前一个等长日期区间。最低能耗纪录取至少 5 km 且能耗为正的行程。月度达成率采用里程表距离，单次行程仍要求完整 GPS 及有效的表显续航缩减。电池健康度仅在有参考容量与有效估值时显示。
- 「账本 → 充电」单条可改价或撤销。批量补录先预览再勾选，每次最多 100 条，同批一起提交。已有 TeslaMate 费用优先。分时估算依赖后台家充围栏、分时电价和足够的采样。周期费用按后台时区记账，无对应日期的月份取月底。开启入账提醒后会向原有通知渠道发送笔数，不包含金额。

车辆图片来自 [Tesla 中国配置器](https://static-assets.tesla.cn/configurator/compositor/?model=my&view=STUD_3QTR&size=1440&options=APBS,IPB9,PPSW,SC04,MDLY,WY19L,MTY87,STY6S,CPF0&bkba_opt=1&crop=0,0,0,0&context=design_studio_2)，保留原始透明背景和阴影。五种图片使用相同配置及不同的[车漆代码](https://service.tesla.com/docs/ModelY/ServiceManual/2025/zh-cn/GUID-769C9625-76EE-467B-B756-C9032AC2B99A.html)，依次为珍珠白、冰河蓝、烈焰红、隐形灰和钻石黑。无需 Tesla App 登录凭证。

## 第一次登录

1. 确认已启用 `ADMIN_PASSWORD`，通过可信的 HTTPS 域名在手机上打开 `https://你的域名/admin/`。反向代理需要转发整个 `/admin/`，保留路径、`Set-Cookie` 和 `X-TeslaMate` 请求头。[服务端设置](../README.md#自托管管理页)
2. 输入域名或含 `/admin/` 的完整 HTTPS 地址，再输入管理密码。登录请求不跟随重定向。若访问地址会跳转，请填写最终服务地址。
3. 勾选「记住密码并自动登录」后，密码按服务地址存入设备钥匙串。App 启动时重新登录，服务会话过期时只自动续登一次。未记住密码时，结束进程或会话过期后需重新输入。账号具备后台管理员权限，能读取车辆位置、改设置和重发通知。
4. 在「我的」可启用设备身份验证，使用设备支持的面容 ID、触控 ID 或设备密码。退出登录会删除保存的密码，保留上次服务地址。手机不会持久化服务器会话 Cookie。

## 页面

| 标签 | 内容 |
| --- | --- |
| 车库 | 多车切换、车况、电量、续航、车锁、哨兵、温度、七日趋势、周期总结。前台按车辆状态请求概览，下拉可刷新。 |
| 行程 | 分页时间轴、日期和地点搜索、里程与能耗筛选、收藏、能耗路线、四种曲线与回放、行程海报。|
| 数据 | 个人纪录、全年热力图、行程日历、电池和能耗趋势、停车时间轴、充电记录、行程详情和各类报告。日期与账本共用。 |
| 账本 | 分类费用、年度预算、记账、充电费补录、充电曲线、站点收藏、CSV 文件保存。仅写消息服务的本地账本。 |
| 我的 | 车辆档案、保养与保险计划、停车寻车、异常事件、外观、Apple 设备。按服务器返回的分组和字段展示功能开关、阈值及规则。支持搜索、版本冲突提示、卡片预览、重试通知、撤销分享、运行统计和登录记录。 |

足迹地图使用 Apple 地图绘制服务器返回的路线与采样密度，遵守隐私断点。开启导出后可保存 GPX、KML 或 GeoJSON。行程卡片里的交互地图通过 App 内的 Safari 视图打开原链接，沿用后台的高德配置和轨迹回放。链接本身可访问行程，分享和导出时请保护位置隐私。

在「账本 → 充电 → 补录电费」填写总金额或每 kWh 单价。单价最多 6 位小数，默认按用电量计算，可切换为充入量。缺少用电量时使用充入量，两者都不可用时请直接填总金额。核对合计后保存，新版可记录单价、计费方式、服务费、停车费和优惠。按实付总金额录入时请留空附加项。车辆或站点常用单价保存在本机。

## 基础版和增强版

两个 IPA 都没有签名。首次真机测试建议用 **Mile**，可沿用之前的签名方式。**MilePlus** 还内含桌面与锁屏小组件、实时活动、Apple Watch 伴侣应用和远程推送注册。使用相同 App ID 时，两者会互相覆盖。

基础版支持图标快捷入口和 Siri「用行迹查车况」。在「我的 → 小组件与通知」授权车况快照后才能查询。增强版的 Widget 和 Watch 也通过此开关读取手机最后同步的摘要，不获取管理员口令、位置或完整行程。手表使用 WatchConnectivity，需配对、安装和连接。关闭共享后需等手表重新连接才能清除它上次收到的摘要。小组件刷新由系统调度。实时活动在充电或行驶中手动开启，未启用后台更新时显示上次读数和同步时间。详见 [WidgetKit](https://developer.apple.com/documentation/widgetkit/keeping-a-widget-up-to-date)、[ActivityKit](https://developer.apple.com/documentation/activitykit/displaying-live-data-with-live-activities) 和 [WatchConnectivity](https://developer.apple.com/documentation/watchconnectivity/wcsession/updateapplicationcontext(_:))。

增强版需为主程序、Widget 扩展和 watchOS 10+ 应用分别准备匹配的签名与描述文件。项目示例标识依次为 `com.teslamatepush.mile`、`com.teslamatepush.mile.widgets`、`com.teslamatepush.mile.watchkitapp`。主程序与 Widget 共用 App Group `group.com.teslamatepush.mile`。主程序使用 Push Notifications 权限。换成自己的标识时同步修改 `project.yml`、`plus.yml`、两个 entitlements 文件和 `Shared/Status.swift`，手表 companion 标识指向主程序。先签扩展和手表，再签主包。当前可选的自动 Ad Hoc 签名只覆盖基础版。

### 可选 Apple 车辆事件推送

仅增强版需要。先参考 [Apple APNs 令牌说明](https://developer.apple.com/documentation/usernotifications/establishing-a-token-based-connection-to-apns) 创建密钥。在服务器项目目录外准备两个文件，允许容器用户 65532 只读，禁止提交密钥。JSON 内容示例为 `{"Team":"你的团队ID","KeyID":"密钥ID","Topic":"主程序的BundleID","Sandbox":false}`。分发签名使用生产环境，开发签名需同时匹配开发推送权限和 Sandbox。合并到已有的 `compose.override.yaml` 中。

```yaml
services:
  teslamate-message-push:
    volumes:
      - /etc/mile/mile-apns.json:/run/secrets/mile-apns.json:ro
      - /etc/mile/mile-apns.p8:/run/secrets/mile-apns.p8:ro
```

重建容器后先开启后台 Apple 推送，再在 App 内打开推送并允许通知。每台手机登记一辆车，使用该车选项。登记有效期 30 天，前台使用时续期。退出时会尝试注销，断网时服务端登记仍可能有效至过期。车辆事件按原有开关和免打扰规则发送，内容只包括事件类型、车辆编号和时间。采用独立的尽力发送，失败不影响飞书、不单独重试。未启用此功能无需挂载文件。

## GitHub Actions 构建

[打开 iOS · Mile 工作流](https://github.com/g1335333249/teslamate-message-push/actions/workflows/ios.yml)。提交 iOS 代码或工作流变更时自动构建，也可点 **Run workflow** 选择 `main` 手动构建。不需要在本机安装 Xcode。流水线只构建真机 Release，使用 XcodeGen 从 `project.yml` 生成工程，在 GitHub 的 macOS 运行器上生成图标并打包。

- **默认构建**。从成功运行的 Artifacts 下载 `Mile-iOS-运行编号`，解压得到 `Mile-unsigned.ipa`。它需要另行签名才能安装到 iPhone/iPad。增强版产物为 `MilePlus-iOS-运行编号`，解压得到 `MilePlus-unsigned.ipa`。未签名产物保留 14 天，不包含任何服务器连接信息。
- **可选 Ad Hoc 签名**。仅限从 `main` 手动运行并勾选 `sign_device`，只适用于已登记的设备。签名步骤不会上传 App Store Connect 或 TestFlight。没有证书时请保持不勾选。

### 配置可选签名

在 Apple Developer 中为自己的明确 App ID 建立 iOS Ad Hoc 描述文件，选中分发证书与测试设备。脚本从描述文件读取 Team ID 和 Bundle ID。后续版本应使用相同身份，避免失去对原钥匙串的访问。

在 GitHub 仓库 `Settings → Environments` 新建 `ios-signing`，建议限制为 `main` 并启用部署审批。将以下值存为该环境的 **Secrets**。请勿粘贴到代码、聊天或普通变量中。

| Secret | 内容 |
| --- | --- |
| `IOS_P12_BASE64` | Apple Distribution 证书及私钥的 .p12 文件，以 Base64 编码 |
| `IOS_P12_PASSWORD` | 导出 .p12 时设置的密码 |
| `IOS_PROFILE_BASE64` | 含目标设备的 .mobileprovision 文件，以 Base64 编码 |
| `IOS_ARCHIVE_PASSWORD` | 独立的高强度随机密码，用来加密签名产物 |

成功后下载 `Mile-device-运行编号`，解开 GitHub 的外层 ZIP，再用支持 7z 的工具和 `IOS_ARCHIVE_PASSWORD` 解开 `Mile-device.7z`，得到 `Mile.ipa`。可通过 Apple Configurator 安装到已登记设备。签名产物保留 2 天，内含描述文件和设备标识，请勿公开分享解密密码或解密后的包。

参考 [GitHub 的 macOS 签名说明](https://docs.github.com/en/actions/how-tos/deploy/deploy-to-third-party-platforms/sign-xcode-applications) 和 [Apple 的 Ad Hoc 描述文件说明](https://developer.apple.com/help/account/provisioning-profiles/create-an-ad-hoc-provisioning-profile/)。
