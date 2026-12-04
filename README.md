# RegionAVD

RegionAVD 根据调用方提交的代理出口公网 IP 设置独立 Android AVD 的时区、首选系统 locale 和 GPS。每次应用查询一次 IP 归属，直接使用该响应的经纬度作为 GPS 目标，重启 Android，再读取客机的实际配置。

## 快速开始

需要 Go 1.24+、JDK 17、Android SDK Command-line Tools 和支持硬件加速的宿主机。以下命令在仓库根目录执行。

### Windows x64

在 Android Studio 的 SDK Manager 中安装 Android SDK Command-line Tools (latest)。用 Windows PowerShell 或 PowerShell 7 运行以下命令。SDK 装在其他目录时修改第一行。

```powershell
$env:ANDROID_HOME = Join-Path $env:LOCALAPPDATA 'Android\Sdk'
$sdkmanager = Join-Path $env:ANDROID_HOME 'cmdline-tools\latest\bin\sdkmanager.bat'
& $sdkmanager --licenses
& $sdkmanager 'platform-tools' 'emulator' 'platforms;android-35' 'build-tools;35.0.0' 'system-images;android-35;google_apis_playstore;x86_64'
& "$env:ANDROID_HOME\emulator\emulator.exe" -accel-check
.\build-windows.ps1
.\build\windows\regionavd-gui.exe
```

`-accel-check` 应返回状态 `0` 和 `WHPX ... is installed and usable`。如果失败，在「启用或关闭 Windows 功能」中启用 **Windows Hypervisor Platform（Windows 虚拟机监控程序平台）**并重启。需要启用 CPU 虚拟化时按 [Android Emulator 的 Windows 指南](https://developer.android.com/studio/run/emulator-acceleration) 操作。

1. 在 Clash 或 Mihomo 选好节点。如果使用本地 HTTP 或 mixed 端口，在面板输入相应地址，例如 `http://127.0.0.1:7897`。使用系统级隧道时可以留空。
2. 点击「读取出口 IP」，也可以手动填入出口公网 IP。点击「启动 / 应用」后，RegionAVD 首次自动创建 Play Store AVD，并打开 Android Emulator 自带的独立 Windows 窗口。
3. 切换节点后再次读取 IP 并点击「启动 / 应用」。面板显示客机时区、locale、GPS 和一致性结果。「停止模拟器」停止客机并保留已经安装的应用，守护进程继续监听。

点击 Android Emulator 窗口里的输入框，即可使用电脑键盘。Windows 版启动 AVD 时会启用硬件键盘，已有 AVD 在关闭并重新启动后生效。Android 的软键盘和输入法语言由客机设置管理。需要手动切换 Gboard 语言时，可以长按软键盘空格。 [Gboard 语言设置](https://support.google.com/gboard/answer/7068494?hl=zh-CN)

面板、CLI 和 `guest-probe.apk` 放在同一目录。Windows 面板把 AVD 及日志放在该目录的 `.regionavd` 下，包括 `regionavd.log` 和 `RegionAVD_API35.emulator.log`。面板启动的守护进程可在关闭面板后继续运行，重新打开面板即可恢复控制。代理地址在守护进程启动时读取，已运行时切换同一代理客户端内的节点即可。Emulator 的 HTTP 代理转发 TCP，网络路由范围见 [Android Emulator 代理文档](https://developer.android.com/studio/run/emulator-networking-proxy)。

也可以只用 Windows CLI。以下命令和面板使用同一个 AVD 目录，从仓库根目录运行。已有面板启动的服务时，可直接调用 `state`、`apply` 和 `reset`。

```powershell
$windowsBuild = (Resolve-Path '.\build\windows').Path
$avdData = Join-Path $windowsBuild '.regionavd'
$cli = Join-Path $windowsBuild 'regionavd.exe'
& $cli check
# 首次创建
& $cli create -work-dir $avdData
$exitIp = '<当前代理出口公网 IP>'
& $cli start -exit-ip $exitIp -work-dir $avdData -probe-apk (Join-Path $windowsBuild 'guest-probe.apk')
```

### macOS

使用 Hypervisor.framework。Apple Silicon 使用 `arm64-v8a`，Intel Mac 使用 `x86_64`。通过 Android Studio 的 SDK Manager 安装 Command-line Tools (latest)，或使用同名独立 SDK 工具。

```sh
export ANDROID_HOME="$HOME/Library/Android/sdk"
case "$(uname -m)" in
  arm64) ABI=arm64-v8a ;;
  x86_64) ABI=x86_64 ;;
esac
```

### Linux

选择已启用硬件虚拟化、且当前用户可读写 `/dev/kvm` 的 Linux 环境。按实际 SDK 路径设置 `ANDROID_HOME`。Linux x86-64 使用 `x86_64`，Linux ARM64 使用 `arm64-v8a`，需要该平台的 Emulator 和对应 Play 镜像可用。

```sh
export ANDROID_HOME="$HOME/Android/Sdk"
case "$(uname -m)" in
  x86_64) ABI=x86_64 ;;
  aarch64) ABI=arm64-v8a ;;
esac
test -r /dev/kvm && test -w /dev/kvm
```

精简 Ubuntu 环境如果报告缺少 Emulator 动态库，可安装系统对应的 `libpulse0`、`libnss3`、`libxkbfile1` 和适用的 Qt/XCB 依赖。

### macOS / Linux 安装、构建和启动

```sh
sdkmanager="$ANDROID_HOME/cmdline-tools/latest/bin/sdkmanager"
"$sdkmanager" --licenses
"$sdkmanager" "platform-tools" "emulator" "platforms;android-35" \
  "build-tools;35.0.0" "system-images;android-35;google_apis_playstore;$ABI"

go build -o regionavd ./cmd/regionavd
bash guest/build.sh
./regionavd check
./regionavd create

export EXIT_IP='<当前代理出口公网 IP>'
./regionavd start -exit-ip "$EXIT_IP"
```

`create` 在 `.regionavd/avd` 新建专用 AVD。后续使用同一目录时直接 `start`。启动命令在前台运行，默认显示模拟器窗口。需要保存验证后的具名快照时，在启动时增加 `-snapshot 名称`。`Ctrl+C` 或 `SIGTERM` 会关闭守护进程并停止它启动的 AVD。

切换代理后，在另一个终端传入新出口 IP。应用操作会重启客机。目标时区改变时，守护进程先按新时区冷启动模拟器。命令收到 HTTP 错误时以非零状态退出，并打印错误 JSON。

```sh
./regionavd state
export NEW_EXIT_IP='<切换后的代理出口公网 IP>'
./regionavd apply -exit-ip "$NEW_EXIT_IP"
./regionavd state
./regionavd reset
```

`reset` 停止 AVD 并清空守护进程中的目标配置。用户分区保留，包含已安装的应用、Google Play 登录状态和持久属性。下一次成功的 `apply` 会启动 AVD 并覆盖地区配置。`reset` 后守护进程继续监听。

## HTTP

默认地址为 `127.0.0.1:8840`。完整接口和返回值见 [HTTP schema](docs/openapi.yaml)，写入顺序与定位来源见 [设计文档](docs/design.md)，插件接入见 [ARCHITECTURE](ARCHITECTURE.md)。

```sh
curl --fail-with-body -H 'Content-Type: application/json' \
  --data "$(printf '{"exit_ip":"%s"}' "$NEW_EXIT_IP")" http://127.0.0.1:8840/apply
curl --fail-with-body http://127.0.0.1:8840/state
curl --fail-with-body -X POST http://127.0.0.1:8840/reset
```

## 已知限制

- v1 管理单个 Android 35 Play Store AVD，使用客机用户 0。更换 `-work-dir`、`-name`、`-console-port` 或 `-listen` 时，在相关命令中使用同一配置。Windows 版本支持 x64；Windows ARM64、macOS HVF 与 Linux ARM64 实机验证为 TBD。
- 服务先尝试 `setprop persist.sys.timezone`。在 Play Store 发行镜像拒绝直接写入时，调用 Android 自带的 `cmd alarm set-timezone`，由系统服务写入同一持久属性。写入或重启后校验失败会返回诊断。
- HTTP 客户端提供实际出口 IP，代理配置和流量路由由调用方负责。GPS 是 IPWhois 对该 IP 位置的估计。缺失或越界的经纬度会在接触客机前报错。启动及每次查询都将响应体写入标准错误日志，最多保留 64 KiB。网络错误发生在收到响应之前时，日志记录网络错误。
- `/state` 先尝试读取新的 GPS fix，也可返回 Android 记录的最后定位与时间戳。GPS 只在应用配置时注入。手动重启或定位服务变化后，检查 `/state` 并按需再次 `apply`。
- Windows 上若 Emulator 报 `0xc0000135`，先在 SDK Manager 重新安装 Android Emulator 并检查 `.regionavd` 下的模拟器日志。`check` 探测 WHPX，Android 和图形窗口在实际启动后才会接受验证。
- 两个平台的构建脚本复用 `build/probe.keystore` 为探针签名。已有 AVD 保留探针时，保留该签名文件以便重新构建并覆盖安装。
- Google Play 测试使用 [Play Billing Lab 和 license tester](https://developer.android.com/google/play/billing/test)。Play 国家、支付风控和购买结果为 TBD，v1 只管理 AVD 的客机地区配置。

## 自测

```sh
go vet ./...
go test -race ./...
bash -n guest/build.sh
```

CI 在 `windows-latest`、`macos-latest` 和 `ubuntu-latest` 运行 lint 与单测，并在 Windows 构建桌面面板。详见 [验收步骤](docs/design.md#验收)。

MIT License。
