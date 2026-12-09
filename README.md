# deepin-lock

把一台**已配对的蓝牙设备**（通常是手机）当作「在场凭证」：带着它离开 → 屏幕自动锁上；回来时在锁屏界面点「手机解锁」或按回车，手机在场就直接进桌面，不在场就用系统密码/指纹。如果手机刚打开蓝牙还没和电脑连上，点按钮后主程序会主动发起一次连接，最多等几秒。

用 Go + [MyGo](https://mygo.run/) 原生 UI 写成：没有 WebView，启动即时。锁屏侧是一个很小的 dde-session-shell 插件，和主程序一起装进**同一个 deb**。

```
你在工位 ←── 手机连着蓝牙 ──→ 屏幕由你使用
你去泡咖啡 ←── 蓝牙断开 ──→ 20 秒后自动锁屏
你端着杯子回来 ←── 按回车 / 点「手机解锁」 + 手机在旁 ──→ 解锁
```

**不会在后台自动解锁。** 锁屏后即使手机一直在旁边，deepin-lock 也不会替你打开屏幕；必须由你在锁屏界面主动点按钮或按回车。插件会先问主程序两件事：

1. 屏幕是否处于锁定状态；
2. 凭证设备此刻在不在场。

两者都满足才把手机当作一次认证因子；否则照常输密码/指纹。锁屏按钮这条路径不调用 logind：插件只问主程序“可不可以”，真正完成解锁的是 DDE 自己的认证流程。

```
┌─ deepin-lock ────────────────────────────────┐
│ 设备在场，屏幕由你使用            监控 [●] │
│ ┌──────────────────────────────────────────┐ │
│ │ ● 在场                     12 秒后自动锁屏 │ │
│ │ ──────────────────────────────────────── │ │
│ │ 屏幕        策略            最近动作      │ │
│ │ 已解锁      任一设备在场    自动锁屏·12:04 │ │
│ └──────────────────────────────────────────┘ │
│ ┌──────────────────────────────────────────┐ │
│ │ 在场凭证                       管理设备   │ │
│ │ ● slim phone  00:11:22:33:44:55   已连接  │ │
│ └──────────────────────────────────────────┘ │
└──────────────────────────────────────────────┘
```

## 已验证环境

| 项目 | 值 |
|---|---|
| 系统 | Deepin 25（`crimson`），DDE 桌面，X11 会话 |
| 架构 | amd64（x86-64） |
| 内核 | 6.18.63-amd64-desktop-rolling |
| 蓝牙 | BlueZ（`bluetooth.service`，D-Bus `org.bluez`） |
| 凭证设备 | Android 手机（Classic A2DP/HFP，已配对） |
| 锁屏通道 | `loginctl lock-session` → `dde-lock` 弹出 |
| 锁屏插件 | dde-session-shell 6.0.71 `LoginPlugin` V2，Qt 6.8 |

自动锁屏在真机上跑通过。插件的 `QPluginLoader` 加载、`GetConfigs`、按钮与主程序的 D-Bus 往返做过 offscreen 集成测试；安装后在真实锁屏上点一次即可确认最终链路。

```
20:05:26  启动，手机已连接，在场
20:06:21  断开手机 → 不在场
20:06:42  已锁屏（loginctl）          ← 宽限 20s + 轮询延迟
之后      手机回连不会自动解锁；锁屏界面提供「手机解锁」，点击会主动连接一次
```

GNOME / KDE / XFCE 也能用自动锁屏（都吃 `loginctl`，锁屏探测另写了 GNOME/XFCE 接口），但没有手机解锁按钮，也没有实测。

## 架构与兼容性

锁屏插件是原生 C++/Qt 的 `.so`，不是脚本，也不是跨架构字节码：

- 本机打出的 deb 是当前架构（这台机器上是 amd64）。Deepin 25 还有 arm64、
  loong64 等架构；每个架构都要在对应机器上重新编译主程序和插件。最省事的
  是在目标架构的 Deepin 25 上装好 `qt6-base-dev`、`g++`，直接运行
  `./packaging/build-deb.sh`，产物的 `Architecture` 跟随本机。
- 仓库自带 `.github/workflows/deb.yml`：push/PR 构建 amd64、arm64 的 deb，
  打 `v*` tag 时把两个 deb 附到 Release。loong64 没有 GitHub 托管 runner，
  工作流里留了 self-hosted 的注释。
- 不要跨架构复制 `.so`。D-Bus 协议本身与架构无关，但插件和主程序必须
  都是本机架构。
- 插件使用 dde-session-shell 的 `LoginPlugin` V2（`api 2.0.0`）。Deepin 23 /
  UOS 等版本可能只有 V1 或不同接口，需要单独适配；当前只验证 Deepin 25 /
  dde-session-shell 6.0.71。
- GNOME / KDE / XFCE 没有 dde-session-shell 的插件加载器；主程序仍会自动
  锁屏，但锁屏没有「手机解锁」按钮，用密码/指纹。
- 性能上插件很小（约 65 KB），复用 dde-lock 已经加载的 Qt；点击只发一次
  D-Bus 调用，锁屏可见时每几秒刷新一次状态文字（隐藏后停止），不做后台轮询。
  ARM / LoongArch 上没有额外算法开销，主要
  是 Qt 本身的占用；主程序 Go 二进制在各架构上重新编译即可。

## 构建与安装

需要 Go 1.27.3+（MyGo 的要求；`go` 会自动下载对应 toolchain）。

打一个包含主程序和锁屏插件的 deb：

```bash
cd deepin-lock
./packaging/build-deb.sh
# 产物：build/linux-<arch>/deepin-lock_<version>_<arch>.deb
```

插件编译需要 Qt 6 开发头文件（`qt6-base-dev`）和 `dpkg-dev`。没有开发环境时，可以用本机已安装的运行时 + 下载的 dev 包搭一个本地 sysroot（以 amd64 为例）：

```bash
QT_HEADERS=/path/to/qt6/include/x86_64-linux-gnu/qt6 \
MOC=/path/to/qt6/libexec/moc \
QT_LIBDIR=/usr/lib/x86_64-linux-gnu \
./packaging/build-deb.sh
```

安装（文件名里的架构按实际替换）：

```bash
sudo apt install ./build/linux-amd64/deepin-lock_<version>_amd64.deb
```

安装时会尝试在已登录且未锁屏的会话里 `systemctl --user try-restart dde-lock`，让 dde-lock 立刻加载新插件，不必重新登录（锁着的会话会被跳过，避免把锁弄丢）。如果这一步没发生，手动执行一次同样的命令，或重新登录。然后启动 deepin-lock，在设置里打开「登录时自动启动」——锁屏按钮需要主程序在后台运行。

开发模式：

```bash
go tool mygo dev     # 只跑主程序；插件需要单独安装
go run .
```

首次启动会在 `~/.config/deepin-lock/config.json` 写入默认配置，日志在
`~/.cache/deepin-lock/deepin-lock.log`。

### GitHub Actions / 发布

`.github/workflows/deb.yml` 会在 push / PR / 手动触发时构建 deb：

- `ubuntu-24.04` → amd64
- `ubuntu-24.04-arm` → arm64（公开仓库的 GitHub 托管 arm64 runner）
- 打 `v*` tag 时，两个 deb 会自动附到 GitHub Release
- loong64 没有 GitHub 托管 runner；工作流里留了 `[self-hosted, linux, loong64]`
  的注释，加一台 self-hosted 机器后取消注释即可

工作流用 Ubuntu 的 Qt6 构建插件；如果要求与 Deepin 25 的 Qt 6.8 完全一致，
可以在 Deepin 25 容器或真机上跑 `packaging/build-deb.sh`，产物一样是单包 deb。

## 使用

1. 安装 deb（安装脚本会尝试让 dde-lock 重新加载插件），启动 deepin-lock。
2. 打开「设备」页，在列表里找到已配对的手机，点「设为凭证」。
   （没配对过？先在系统蓝牙设置里配对。）
3. 回「概览」页，确认状态是「在场」。
4. 设置页打开「登录时自动启动」（写入 `~/.config/autostart/`，可随时关掉）。
5. 锁屏后：手机在场时，锁屏会默认选中「手机解锁」，点按钮或按回车即可；
   手机不在场时，锁屏会沿用你上次用的密码/指纹，也可以主动切到「手机解锁」，
   它会先尝试连接几秒。

关掉窗口只是收进托盘。托盘菜单可以暂停监控、立即锁屏、退出。

## 规则（也是安全边界）

界面上能调，配置文件里也能改：

| 设置 | 默认 | 含义 |
|---|---|---|
| `grace_disconnect_sec` | 20 | 设备断开后等这么久才锁屏，起身倒水不会锁 |
| `policy` | `any` | `any` 任一设备在场即在场；`all` 全部在场才算 |
| `notify` | `true` | 只在手机参与时通知：自动锁屏、手机解锁；手动锁屏/手动解锁不通知 |
| `raise_on_departure` | `true` | 设备离开时把窗口提到前台，直接看到倒计时和「延后 5 分钟」 |
| `lock_on_startup` | `true` | 启动时设备不在也按规则锁屏 |

此外，几条不可妥协的行为：

- **只在锁屏上、由你主动解锁**。手机在场不会自动打开屏幕；需要你点「手机解锁」
  或按回车。锁屏插件只检查「屏幕已锁定」和「设备在场」——任何锁都可以在你
  主动点击时用手机打开。
- **点击时按需连接一次手机**。缓存里手机不在场时，主程序会主动发起一次蓝牙
  连接（最多几秒），而不是永远等你先连上；它不会在后台反复回连。
- **锁屏按钮不调用 logind 解锁**。主程序只回答插件“可不可以”；真正解锁由
  dde-session-shell 完成。主程序自己的界面里没有解锁按钮：屏幕锁着时它本来
  就够不到。
- **你手动锁的屏不碰**。按 Win+L 之类自己锁的屏，deepin-lock 不会在后台接管
  或自动解锁；但你在锁屏界面主动点「手机解锁」且手机在场时，可以用手机打开
  它——这是一次用户动作。
- **通知只跟手机有关**。自动锁屏（手机离开）和手机解锁会通知；手动锁屏、
  密码/指纹解锁都不发通知。
- **尊重手动解锁**。你把它上的锁解开后，如果设备在场，下次带着设备离开仍会
  锁屏；如果设备不在场（你正坐在桌前没带手机），则等设备回来并再次离开后才
  继续自动锁屏，不会把你反复锁在外面。
- **蓝牙读不到就当成不在场**，宁可锁屏也不把桌面亮着；锁屏按钮也会拒绝。
- **锁的归属会持久化**，进程重启后仍能知道自己上过锁（超过 12 小时的旧记录
  会被丢弃，避免误判）。
- **只跑一个实例**。第二次启动会提示「已在运行（pid N）」，并把已有窗口提到
  前台；锁按固定路径加文件锁，改名后的副本、用不同 `-o` 编出的二进制也会被
  拦住，避免两个进程同时操作锁屏。

## 设计取舍

| 做法 | 原因 |
|---|---|
| 锁屏按钮做成 dde-session-shell 的 `LoginPlugin` 自定义认证因子 | 这是 DDE 锁屏唯一稳定的用户态入口；不用 PAM、不改系统认证配置 |
| 插件通过会话总线问主程序，主程序只回“可不可以” | 手机在场 + 屏幕锁定的判断留在主程序；解锁仍由 DDE 完成 |
| 插件把任意 token 交给 DA 的 CustomTx | DA 对自定义认证只要求“本地验证通过”，不需要真的密码 |
| 解锁点击时按需 `ConnectPath`，不在后台重连 | 手机刚开蓝牙时通常不会自己连回来；由用户动作触发一次连接，既符合意图也不打扰 |
| 订阅 BlueZ 的 `PropertiesChanged` / `InterfacesAdded` 事件，轮询只作兜底 | 断开和回连即时感知，不必等下一个轮询周期 |
| 蓝牙读取失败时按"不在场"处理（fail-closed） | 凭证无法验证时宁可锁屏，不把桌面亮着 |
| 对刚发起的锁设置 3 秒稳定窗口 | 桌面锁屏有动画，期间的读数会闪烁；照单全收会误判成手动解锁 |
| 锁归属写入状态文件 | 进程重启后仍知道自己上过锁（超 12 小时丢弃） |
| 锁失败后 10 秒退避重试 | 避免失败时空转 |
| 固定路径文件锁 + MyGo 单实例锁 | 改名副本、不同 `-o` 的构建也不会同时驱动锁屏 |

## 配置示例

`~/.config/deepin-lock/config.json`：

```json
{
  "version": 1,
  "enabled": true,
  "policy": "any",
  "devices": [
    {
      "address": "00:11:22:33:44:55",
      "name": "slim phone",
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

## 开发

```bash
go test ./...        # 状态机、模型与锁屏 IPC 测试
go vet ./...
go tool mygo dev
./plugin/build-local.sh   # 只编锁屏插件
```

结构：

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

端到端自动化测试（可在外部驱动窗口）：

```bash
go build -tags e2e -o /tmp/deepin-lock-e2e .
MYGO_AUTOMATION=/tmp/app.sock /tmp/deepin-lock-e2e &
mygo-automation open --socket /tmp/app.sock
mygo-automation snapshot -i
```

## 已知限制

- 锁屏手机解锁按钮只适用于 Deepin 25 / dde-session-shell 6.x。GNOME / KDE /
  XFCE 只有自动锁屏，锁屏仍需输密码。
- 插件在主程序之后才编译/安装；安装或升级 deb 时会尝试在未锁屏的会话里
  `systemctl --user try-restart dde-lock`。若安装脚本无法触达用户会话，仍可
  手动执行该命令或重新登录。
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
