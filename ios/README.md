# 行迹 · TeslaMate 管理端

iOS 和 iPadOS 17 及以上版本。SwiftUI 直接访问现有的 `/admin/` JSON 接口。无需为手机暴露 MQTT、PostgreSQL 或 Docker 端口，也无需增加服务端环境变量。

## 第一次登录

1. 确认已启用 `ADMIN_PASSWORD`，通过可信的 HTTPS 域名在手机上打开 `https://你的域名/admin/`。反向代理需要转发整个 `/admin/`，保留路径、`Set-Cookie` 和 `X-TeslaMate` 请求头。[服务端设置](../README.md#自托管管理页)
2. 输入域名或含 `/admin/` 的完整 HTTPS 地址，再输入管理密码。登录请求不跟随重定向。若访问地址会跳转，请填写最终服务地址。
3. 勾选「记住密码并自动登录」后，密码按服务地址存入设备钥匙串。App 启动时重新登录，服务会话过期时只自动续登一次。未记住密码时，结束进程或会话过期后需重新输入。账号具备后台管理员权限，能读取车辆位置、改设置和重发通知。
4. 在「管理」可启用设备身份验证，使用设备支持的面容 ID、触控 ID 或设备密码。退出登录会删除保存的密码，保留上次服务地址。手机不会持久化服务器会话 Cookie。

## 页面

| 标签 | 内容 |
| --- | --- |
| 车库 | 多车切换、车况、电量、续航、车锁、哨兵、温度、七日趋势、周期总结。前台每 10 秒请求概览，下拉可刷新。 |
| 数据 | 行程日历、电池和能耗趋势、停车时间轴、充电记录、行程详情和各类报告。日期与账本共用。 |
| 账本 | 分类费用、年度预算、记账、充电费补录、充电曲线、站点收藏、CSV 文件保存。仅写消息服务的本地账本。 |
| 管理 | 按服务器返回的分组和字段展示功能开关、阈值及规则。支持搜索、版本冲突提示、卡片预览、重试通知、撤销分享、运行统计和登录记录。 |

足迹地图使用 Apple 地图绘制服务器返回的路线与采样密度，遵守隐私断点。开启导出后可保存 GPX、KML 或 GeoJSON。行程卡片里的交互地图通过 App 内的 Safari 视图打开原链接，沿用后台的高德配置和轨迹回放。链接本身可访问行程，分享和导出时请保护位置隐私。

在「账本 → 充电 → 补录电费」填写总金额或每 kWh 单价。单价最多 6 位小数，默认按用电量计算，可切换为充入量。缺少用电量时使用充入量，两者都不可用时请直接填总金额。核对合计后保存，账本仅记录最终金额（精确到分）。

## GitHub Actions 构建

[打开 iOS · Mile 工作流](https://github.com/g1335333249/teslamate-message-push/actions/workflows/ios.yml)。提交 iOS 代码或工作流变更时自动构建，也可点 **Run workflow** 选择 `main` 手动构建。不需要在本机安装 Xcode。流水线只构建真机 Release，使用 XcodeGen 从 `project.yml` 生成工程，在 GitHub 的 macOS 运行器上生成图标并打包。

- **默认构建**。从成功运行的 Artifacts 下载 `Mile-iOS-运行编号`，解压得到 `Mile-unsigned.ipa`。它需要另行签名才能安装到 iPhone/iPad。未签名产物保留 14 天，不包含任何服务器连接信息。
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
