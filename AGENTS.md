# 给 AI agent

想**使用**小灵通操控手机：运行 `dist/xlt.exe skill install`（发布包里是同目录的 `xlt.exe`），然后阅读它输出的 SKILL.md。

想**修改**小灵通：

- 新增或修改功能只改 `internal/ops` 里的功能表，CLI、HTTP、MCP 和手册会自动更新。每个功能的 `Examples` 都会被测试解析。
- 改了 `helper/` 要运行 `scripts/build-helper.sh`；改了任何 Go 或 web 文件要运行 `scripts/build.sh`。
- `internal/device/assets/scrcpy-server` 的版本必须和 `session.go` 里的 `scrcpyVersion` 一致。
- 真机可能有别人在用：不要 `adb kill-server`，不要按电源键或休眠（会锁屏），测试只操作 `com.xlt.demo`。
