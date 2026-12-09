# deepin-lock 开发说明

面向使用者的安装和使用说明在仓库根目录的 [README](../README.md)。

## 从源码构建

需要 Go 1.27.3+（MyGo 的要求；`go` 会自动下载对应 toolchain）、Qt 6 开发头文件（`qt6-base-dev`）和 `dpkg-dev`。

```bash
cd deepin-lock
./packaging/build-deb.sh
# 产物：build/linux-<arch>/deepin-lock_<version>_<arch>.deb
```

没有 Qt 开发环境时，可以用本机运行时 + 下载的 dev 包搭一个本地 sysroot（以 amd64 为例）：

```bash
QT_HEADERS=/path/to/qt6/include/x86_64-linux-gnu/qt6 \
MOC=/path/to/qt6/libexec/moc \
QT_LIBDIR=/usr/lib/x86_64-linux-gnu \
./packaging/build-deb.sh
```

开发模式：

```bash
go tool mygo dev          # 只跑主程序；插件需要单独安装
go run .
./plugin/build-local.sh   # 只编锁屏插件
```

首次启动会在 `~/.config/deepin-lock/config.json` 写入默认配置，日志在
`~/.cache/deepin-lock/deepin-lock.log`。

## 发布

`.github/workflows/deb.yml` 在 push / PR / 手动触发时构建 deb：

- `ubuntu-24.04` → amd64
- `ubuntu-24.04-arm` → arm64（公开仓库的 GitHub 托管 arm64 runner）
- 推 `v*` tag 时，两个 deb 会通过 `softprops/action-gh-release` 自动附到 GitHub Release
- loong64 没有 GitHub 托管 runner；工作流里留了 `[self-hosted, linux, loong64]`
  的注释，加一台 self-hosted 机器后取消注释即可

发布新版本：

```bash
git tag -a v1.0.1 -m "deepin-lock 1.0.1"
git push origin v1.0.1
```

工作流用 Ubuntu 的 Qt6 构建插件；如果要求与 Deepin 25 的 Qt 6.8 完全一致，
可以在 Deepin 25 容器或真机上跑 `packaging/build-deb.sh`，产物一样是单包 deb。

安装/升级时的 `postinst` 会对已登录且未锁屏的会话执行
`systemctl --user try-restart dde-lock`，让新插件立刻生效；`postrm` 在卸载时做同样的事，
把插件从 dde-lock 里卸掉。锁着的会话会跳过，避免把锁弄丢。

## 测试与自动化

```bash
go test ./...        # 状态机、模型与锁屏 IPC 测试
go vet ./...
```

端到端自动化测试（可在外部驱动窗口）：

```bash
go build -tags e2e -o /tmp/deepin-lock-e2e .
MYGO_AUTOMATION=/tmp/app.sock /tmp/deepin-lock-e2e &
mygo-automation open --socket /tmp/app.sock
mygo-automation snapshot -i
```

## 源码结构

```
main.go                    应用装配：窗口、托盘、通知、自启动、D-Bus 客户端
view.go                    原生 UI：概览 / 设备 / 设置三个页签
model.go                   视图模型：monitor 快照 → 信号的映射
internal/monitor/          状态机（安全规则的唯一出处）+ 事件循环
internal/lockapi/          会话总线上的锁屏解锁请求（Unlock / Status）
internal/bluez/            BlueZ D-Bus 读写与事件订阅
internal/session/          logind 锁屏；DDE/GNOME/XFCE 状态探测
internal/config/           配置读写、脏文件备份、字段收敛
internal/store/            锁归属的持久化（重启后知道自己上过锁）
internal/icons/            运行时绘制托盘图标（不用图片资源）
plugin/                    dde-session-shell 登录插件（手机解锁按钮）
packaging/build-deb.sh     主程序 + 插件打成一个 deb
automation_e2e.go          e2e 构建标签下的自动化插件导入
```

插件依赖 dde-session-shell 的 V2 插件接口头文件，已随源码放在
`plugin/include/`（来自 dde-session-shell，GPL-3.0-or-later）。主程序是 MIT；
插件按 GPL-3.0-or-later 分发。

## 架构与兼容性

锁屏插件是原生 C++/Qt 的 `.so`，不是脚本，也不是跨架构字节码：

- 本机打出的 deb 是当前架构。Deepin 25 还有 arm64、loong64 等架构；每个架构
  都要在对应机器上重新编译主程序和插件。最省事的是在目标架构的 Deepin 25 上
  装好 `qt6-base-dev`、`g++`，直接运行 `./packaging/build-deb.sh`。
- 不要跨架构复制 `.so`。D-Bus 协议本身与架构无关，但插件和主程序必须
  都是本机架构。
- 插件使用 dde-session-shell 的 `LoginPlugin` V2（`api 2.0.0`）。Deepin 23 /
  UOS 等版本可能只有 V1 或不同接口，需要单独适配；当前只验证 Deepin 25 /
  dde-session-shell 6.0.71。
- GNOME / KDE / XFCE 没有 dde-session-shell 的插件加载器；主程序仍会自动
  锁屏，但锁屏没有「手机解锁」按钮，用密码/指纹。
- 性能上插件很小（约 70 KB），复用 dde-lock 已经加载的 Qt；点击只发一次
  D-Bus 调用，锁屏可见时每 3 秒刷新一次状态文字（隐藏后停止）。主程序是
  Go 二进制，各架构上重新编译即可。

### 验证环境

| 项目 | 值 |
|---|---|
| 系统 | Deepin 25（`crimson`），DDE 桌面，X11 会话 |
| 架构 | amd64（x86-64） |
| 内核 | 6.18.63-amd64-desktop-rolling |
| 蓝牙 | BlueZ（`bluetooth.service`，D-Bus `org.bluez`） |
| 凭证设备 | Android 手机（Classic A2DP/HFP，已配对） |
| 锁屏通道 | `loginctl lock-session` → `dde-lock` 弹出 |
| 锁屏插件 | dde-session-shell 6.0.71 `LoginPlugin` V2，Qt 6.8 |

自动锁屏在真机上跑通过。插件的 `QPluginLoader` 加载、`GetConfigs`、按钮与主程序的
D-Bus 往返做过 offscreen 集成测试；安装后在真实锁屏上点一次即可确认最终链路。

```
20:05:26  启动，手机已连接，在场
20:06:21  断开手机 → 不在场
20:06:42  已锁屏（loginctl）          ← 宽限 20s + 轮询延迟
之后      手机回连不会自动解锁；锁屏界面提供「手机解锁」，点击会主动连接一次
```

## 设计取舍

| 做法 | 原因 |
|---|---|
| 锁屏按钮做成 dde-session-shell 的 `LoginPlugin` 自定义认证因子 | 这是 DDE 锁屏唯一稳定的用户态入口；不用 PAM、不改系统认证配置 |
| 插件通过会话总线问主程序，主程序只回“可不可以” | 手机在场 + 屏幕锁定的判断留在主程序；解锁仍由 DDE 完成 |
| 解锁点击时按需 `ConnectPath`，不在后台重连 | 手机刚开蓝牙时通常不会自己连回来；由用户动作触发一次连接，既符合意图也不打扰 |
| 订阅 BlueZ 的 `PropertiesChanged` / `InterfacesAdded` 事件，轮询只作兜底 | 断开和回连即时感知，不必等下一个轮询周期 |
| 蓝牙读取失败时按“不在场”处理（fail-closed） | 凭证无法验证时宁可锁屏，不把桌面亮着 |
| 对刚发起的锁设置 3 秒稳定窗口 | 桌面锁屏有动画，期间的读数会闪烁；照单全收会误判成手动解锁 |
| 锁归属写入状态文件 | 进程重启后仍知道自己上过锁（超 12 小时丢弃） |
| 锁失败后 10 秒退避重试 | 避免失败时空转 |
| BlueZ / logind 调用全部带超时，慢调用在 monitor 锁之外 | 蓝牙或会话总线卡住时，窗口不会被拖住 |
| 固定路径文件锁 + MyGo 单实例锁 | 改名副本、不同 `-o` 的构建也不会同时驱动锁屏 |

## 配置文件

`~/.config/deepin-lock/config.json`：

```json
{
  "version": 1,
  "enabled": true,
  "policy": "any",
  "devices": [
    {
      "address": "00:11:22:33:44:55",
      "name": "my phone",
      "alias": "我的手机",
      "icon": "phone",
      "role": "phone"
    }
  ],
  "grace_disconnect_sec": 20,
  "poll_interval_sec": 2,
  "notify": true,
  "raise_on_departure": true,
  "lock_on_startup": true
}
```

改完保存即可，运行中的程序会在一两秒内自动重载（编辑器写到一半的文件会被
忽略，不会当成损坏配置备份掉）。旧版本留下的 `relock_cooldown_sec` 等字段会
被忽略。

## 已知限制

- 锁屏手机解锁按钮只适用于 Deepin 25 / dde-session-shell 6.x。GNOME / KDE /
  XFCE 只有自动锁屏，锁屏仍需输密码。
- 主程序必须在运行（建议打开「登录时自动启动」），否则插件按钮会提示
  “deepin-lock 未运行”。
- 手机蓝牙关闭、不在范围，或手机拒绝连接时，点击「手机解锁」会等几秒后
  提示改用密码；重试一次通常就能连上。手机不在场时锁屏默认不再选中
  「手机解锁」，而是沿用上次用的密码/指纹。
- 只在 Deepin 25 / DDE / X11 上做过真机验证；其他桌面靠 `loginctl`，未实测。
- 蓝牙在场判断是“当前链路是否连着”，不是 RSSI 距离测量。设备离开范围
  或关机都会断开，这一点足够用；但如果你在蓝牙范围内手动关掉手机蓝牙，
  同样会触发锁屏。
- 锁屏壁纸由 `dde-session-shell` 自己决定：它把用户的
  `GreeterBackground` 做模糊并压暗后作为背景，没有额外壁纸时会显示纯色。这
  与 deepin-lock 用哪条通道锁屏无关，属于 DDE 的显示行为。
- 托盘图标依赖桌面的 StatusNotifierItem 支持（DDE、KDE、带 AppIndicator
  扩展的 GNOME 可以；纯 GNOME 无扩展则看不到，可让窗口保持打开）。
