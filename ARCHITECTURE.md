# ARCHITECTURE

```text
Windows 面板、CLI 或 Cage 插件
               |
        127.0.0.1 HTTP + JSON
               |
        internal/control.Service
           /                \
  Lookup + Catalog       Guest 接口
  IPWhois + 时区校验    AVD + ADB + 客机探针
```

## Windows 桌面面板

WinForms 面板负责查出口 IP、调用本地 CLI 预检和创建 AVD，再通过三个 HTTP 接口显示和控制客机。Windows 驱动调用 SDK 自带的 `emulator.exe` 和 `adb.exe`，要求 WHPX。Android Emulator 自己绘制客机窗口。

## 插件接入

Cage 插件在实际出口切换完成后获得公网 IP，向 `POST /apply` 提交 `{"exit_ip":"…"}`。收到 200 时，响应中的 `observed` 是重启后的客机读数。插件可以用 `GET /state` 检查后续偏差，用 `POST /reset` 停止这次客机会话。HTTP 409 的 `error.code` 区分并发操作中的 `busy` 和重启之后的 `verification_failed`。

插件把守护进程当作独立本地服务。HTTP 方式与 CLI 共用同一套控制器。进程内集成时，可在本仓库为另一种传输写适配器，调用 `Service.Apply/State/Reset`，通过 `Lookup` 和 `Guest` 接口替换依赖。

进程管理者运行 `regionavd create` 和 `regionavd start`。启动可在健康检查通过后保存一个快照，退出信号关闭进程及其子模拟器。插件和 CLI 可使用同一个已启动的守护进程。
