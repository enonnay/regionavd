# 设计

## 数据流

1. 调用方取得代理当前公网出口 IP，交给启动参数或 `POST /apply`。
2. 控制器解析 IP 并向 IPWhois 查询一次。响应必须包含同一 IP、国家代码、IANA 时区，以及有效的经纬度。服务把 HTTP 状态和响应体写入结构化日志。网络、HTTP、JSON 或字段失败直接返回。
3. 目录查验国家与时区是否对应。目标时区取响应的 IANA ID，locale 由同一国家代码经 CLDR 的 likely-subtags 选出主语言，再组合为 BCP 47 `语言-地区`。英语结果限于 v1 明确支持的地区。GPS 取同一响应的 `latitude` 和 `longitude`。
4. Emulator 检查宿主机的 WHPX（Windows）、KVM（Linux）或 HVF（macOS），使用 `-accel on -timezone <目标时区>` 冷启动。目标时区改变时先关闭旧的 Emulator 进程，再带新参数启动。这样首次冷启动与客机重启使用同一个时区目标。守护进程钉住所管理的 AVD、控制台端口和镜像包，并检查用户 0 已启用 Play Store。
5. 关闭客机的自动时区，尝试 `setprop persist.sys.timezone`。若发行镜像拒绝直接写入，使用系统 Alarm 服务把同一个时区写入持久属性。写用户 0 的 `system_locales` 并启用客机定位。给 SettingsProvider 留出落盘时间，再发送 `adb reboot`，等待新的 Linux boot ID 和用户 0 解锁。首次初始化覆盖持久值时，按同一目标再写入并重启一次。
6. 在 Android 启动 GPS 监听，通过模拟器控制台 `geo fix <经度> <纬度>` 注入目标位置。探针读取 Android 运行时自报的时区、首选系统 locale 和 GPS。驱动还检查持久时区属性和用户 0 的 locale 设置。目标与客机读数全部匹配时完成应用。

应用操作串行执行。查询和派生失败发生在接触 AVD 之前。客机写入开始后发生错误时，保留本次目标和错误供 `/state` 查看。重试须提交一次新的 `apply`。启动阶段出现错误会返回非零退出码并收回守护进程已创建的模拟器进程。运行期间 `/state` 对已知偏差返回 `inconsistent`，对缺少读数的情况返回 `unknown`。GPS 比较允许经纬各 0.0002° 的取整差异。

## 时区校验和 GPS 来源

[timezone-regions.csv](../internal/region/timezone-regions.csv) 来自 IANA tzdb 2025b，用于核对响应中的国家和时区组合。数据合并 `zone.tab`、`zone1970.tab` 的国家代码，并通过 `backward` 补充别名。

IPWhois 的经纬度是对 IP 位置的估计。同一时区的两个出口可以分别获得各自的定位。`desired.gps` 是查询坐标，`desired.gps_city` 是查询返回的城市标签，缺失时为空。`desired.coordinate_data` 标识查询提供方。

启动时可用 `-cities path/to/file.csv` 替换校验数据。新表首行为 `timezone,countries`。旧版 `timezone,city,countries,latitude,longitude` 格式仍可用，校验时读取其中的时区与国家列。以 `#` 开头的行是注释，多个国家用 `|` 分隔，每个时区占一行。

来源见 [IANA 2025b](https://data.iana.org/time-zones/releases/tzdata2025b.tar.gz)、[IPWhois API 文档](https://ipwhois.io/documentation) 和 [Android Emulator console](https://developer.android.com/studio/run/emulator-console)。

## 验收

| 项 | 操作与判定 |
| --- | --- |
| 1. 国家切换 | 记录宿主时区和 locale，再用两个不同国家的公网出口 IP 连续应用。每次记录客机 boot ID、`observed.timezone` 和 `observed.locale`，确认 boot ID 更新，两者随目标变化，宿主设置保持一致。 |
| 2. GPS | 用两个同属一个时区的 IP，核对每次查询日志中的经纬度与 `desired.gps` 完全一致，确认 `observed.gps` 在容差以内。 |
| 3. 查询失败 | 让服务返回 HTTP 错误、拒绝受保留的查询 IP，或返回缺失或越界的经纬度。启动非零退出，标准错误记录原因和收到的原始响应，ADB 和 Emulator 未写入客机。 |
| 4. 不一致 | 应用成功后，针对该 AVD 手动改变一个客机属性，再用 `/state` 检查 `consistency` 和具体字段。 |
| 5. 加速 | 在 WHPX、当前用户的 KVM 访问或 HVF 不可用的主机运行 `regionavd check`，确认失败并提示相应后端。 |

新版使用真实 IPWhois 响应和测试 AVD 驱动，验证圣何塞与东京的查询坐标原样进入 `/apply` 的 GPS 目标。回归单测覆盖同一时区使用不同坐标，以及缺失或无效坐标时的错误。

Windows x64 实测使用 Android Emulator 37.3.10、WHPX 和 API 35 Play Store 镜像。通过 CLI 启动时确认原生窗口和 1080 × 2400 客机显示。美国和日本测试 IP 切换后客机 boot ID 改变，时区、locale 和 GPS 各自通过核对，宿主时区与 locale 保持原样。手动改变客机 locale 设置时，`/state` 返回 `inconsistent` 和 `locale_setting` 偏差。

旧版时区代表点实现曾在 WSL2/Linux x86-64 的 KVM 上使用 Android Emulator 37.3.10 验证。API 35 Play Store 客机完成了国家切换、重启后配置读取、GPS 注入、一致性检查、快照和重置。普通 Linux 用户没有 KVM 访问权限时，`check` 明确报告 `/dev/kvm` 权限错误。
