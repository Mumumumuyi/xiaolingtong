<img src="https://raw.githubusercontent.com/Mumumumuyi/xiaolingtong/main/web/icon.svg" width="96" alt="小灵通图标">

# 小灵通

把安卓手机投到电脑上看和操作，并让 AI agent 完整操控手机。USB 和局域网都能用，手机上不装 App。

## 开始使用

1. 从 [Releases](https://github.com/Mumumumuyi/xiaolingtong/releases/latest) 下载 zip 并解压。
2. 手机打开开发者选项里的「USB 调试」。小米手机还要打开「USB 调试（安全设置）」和「USB 安装」。
3. 插上数据线，双击 `小灵通.exe`。
4. 需要 adb。没有的话运行 `winget install Google.PlatformTools`，或把 `adb.exe` 放到同一个文件夹。

窗口里：鼠标左键点和拖，右键返回，中键回主页，滚轮滚动，按住 Ctrl 拖动是双指缩放，直接打字（含中文）输入，拖 APK 进来安装，拖其它文件存到手机。

**熄屏操控**（月亮按钮，Alt+B）：手机黑屏并锁住触摸，防止误碰；手机照常工作，电脑上照常看和操作。按一下手机电源键就恢复，小灵通退出或断开也会自动恢复。

## 给 AI agent 用

让 agent 运行：

```
xlt skill install
```

它会把使用手册装进自己的 skills 文件夹（自动识别 `~/.claude`、`~/.codex`、`~/.agents`，或用 `--dir` 指定）。只想阅读不安装就用 `xlt skill show`。

三种调用方式，功能名和参数完全相同：

- 命令行：`xlt ui`、`xlt tap 登录`、`xlt batch "tap 登录" "wait 首页"`
- MCP：`xlt mcp`
- HTTP：`xlt api` 查看地址和令牌，OpenAPI 描述在 `/api/v1/openapi.json`

全部功能见 `xlt help`。

## 安全

- 服务只监听本机，固定用随机选定的端口 **41241**（被占用时自动换一个空闲的随机端口），所有请求都要令牌。
- 卸载、清数据等操作要确认；测试机可以在窗口的「连接与设置」里放开。重启手机总是要确认。
- 用户随时可以在窗口里点「接管」，agent 的操作会全部暂停。
- 每次操作都记录在 `%LOCALAPPDATA%\xiaolingtong\logs`，输入的文字只记字数。

## 已知限制

- 锁屏（有密码时）、银行等受系统保护的画面是黑的，这是系统限制。
- 游戏、视频等自绘画面读不到控件，只能看截图用坐标操作。
- 同一时刻系统只允许一个程序读界面控件。小灵通用完会立刻让出，但和 uiautomator、Appium 同时读时仍可能要重试。

## 开发

需要 Go、JDK 17 以上和 Android SDK（build-tools、platforms）。

```bash
bash scripts/build-helper.sh    # 手机端助手（helper/）
bash scripts/build.sh           # dist/xlt.exe 和 dist/小灵通.exe
go test ./...
bash scripts/build-testapp.sh   # 测试用 App
python scripts/e2e.py           # 真机端到端测试，只操作测试 App
python scripts/build-icon.py    # 改了图标（web/icon.svg、cmd/xlt/icon-small.svg）才需要
```

| 目录 | 内容 |
| --- | --- |
| `internal/adb` | adb 协议，直接和 adb 服务通信 |
| `internal/device` | 手机管理、投屏、录屏、手机端助手的连接 |
| `internal/ops` | 全部功能的唯一定义；CLI、HTTP、MCP、手册都由它生成 |
| `internal/daemon` | HTTP、WebSocket、MCP 服务 |
| `internal/skill` | agent skill |
| `helper` | 手机端助手（Java） |
| `web` | 投屏窗口 |

投屏使用 [scrcpy](https://github.com/Genymobile/scrcpy) 5.0.1 的官方服务端（Apache-2.0），图标来自 [Lucide](https://lucide.dev)（ISC），许可见 `third_party`。

## 许可

Copyright (C) 2026 Mumumumuyi

小灵通以 [GNU AGPL v3](LICENSE) 开源。你可以自由使用、修改和分发；只要把小灵通或基于它的作品分发给别人，或者改过之后通过网络提供给别人用，就必须以同样的许可公开对应的全部源代码。

`third_party` 里列出的第三方组件沿用各自的许可。
