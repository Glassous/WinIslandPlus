# WinIslandPlus

面向 Windows 11 的原生桌面灵动岛，使用 Go 与 [MyGo](https://github.com/egoist/mygo) 实现界面、窗口与系统集成。直接接入 Windows 系统媒体会话（SMTC），单个可执行文件即可运行，不依赖 WebView2、浏览器运行时或前端构建链。

<p align="center">
  <img src="docs/island-pill.png" width="49%" alt="胶囊态：屏幕顶部居中的黑色胶囊" />
  <img src="docs/island-expanded.png" width="49%" alt="展开态：媒体控制卡片" />
</p>

## 功能

### 灵动岛与媒体控制

- **媒体感知**：通过系统 SMTC（`GlobalSystemMediaTransportControlsSessionManager`）读取任意播放器的标题、艺术家、专辑、封面、播放状态、播放速率和进度，不依赖特定播放器。播放中优先选择正在播放的会话，并在切歌、播放器元数据短暂缺失时做平滑处理。
- **胶囊态**：黑色半透明胶囊，左侧显示封面（无封面时以频谱占位），右侧可选三种样式：
  - **歌词**：显示当前句并随句子长度对称伸展；
  - **频谱**：播放时跳动、暂停时静止；
  - **进度环**：从 12 点方向随播放进度绕行一圈。
- **展开态**：圆角深色卡片，包含封面、标题、歌手、当前歌词与下一句、已播/剩余时间、可拖动的进度条，以及上一首 / 播放暂停 / 下一首按钮；按钮带悬停与按压反馈。
- **独立状态岛**：媒体岛与 DeepSeek Harness 状态岛可同时显示。两者收起时并排居中，媒体岛收缩为圆形；展开任意一个时只展开该岛，另一个留在胶囊行，并支持上下布局与底部镜像布局。
- **位置与尺寸**：支持顶部居中（默认）、左上角、右上角、底部居中，以及设置窗口打开期间拖动岛体自定义落位；胶囊宽度可在设置中调节（60–96）。
- **自动收起**：默认在展开后一段时间无操作自动收起（时长可调），暂停播放时也可自动收起，点击岛外或再次点击岛体即可收起。

### 歌词系统

- **多格式解析**：支持 LRC（含单行多时间标签与 `[offset]` 偏移）和网易云 YRC 逐字歌词，统一解析为「行 + 逐字时间」结构。
- **进度高亮**：当前句按句子时长或 YRC 逐字时间推进高亮；展开卡片中显示当前句、下一句预览与底部渐隐羽化，长句自动滚动。
- **本地优先**：优先读取 `%LOCALAPPDATA%\WinIslandPlus\lyrics` 与 `%LOCALAPPDATA%\WinIslandPlus-MyGo\lyrics` 中的 `.lrc`、`.yrc`、`.txt` 文件，按 `曲名`、`歌手 - 曲名` 或 `曲名 - 歌手` 匹配；非 UTF-8 文件会尝试按 GB18030 解码。也支持同目录下的 `曲名.yrc`。
- **在线匹配**：启用在线匹配后，本地未命中且缓存未命中时并发查询**网易云音乐**、**QQ 音乐**和 **LRCLIB**，按曲名、歌手、时长综合评分择优，优先采用带逐字时间的歌词。一次没找到会在短时间内自动重试两次。
- **缓存**：解析结果按歌曲与时长写入 `%LOCALAPPDATA%\WinIslandPlus\cache\`，下次播放直接命中；设置或托盘菜单中的「刷新歌词」会跳过缓存重新检索（本地文件仍然优先）。
- **偏移校准**：支持「播放器偏移」和「本曲偏移」两级，均可在设置中按 ±100 ms 调整（范围 ±5 秒），正值让歌词提前、负值让歌词延后，点击数值可归零；偏移数据随配置持久化。
- **旧配置迁移**：首次运行（尚无 `settings-mygo.json`）时会读取旧版 `settings.json` 与 `lyrics-offsets.json` 中可识别的设置与逐曲偏移。

> 歌词系统的交互与实现思路参考了 [TaskbarLyrics](https://github.com/ANYNC/TaskbarLyrics)，感谢原作者的开源分享。

### DeepSeek Harness 状态岛

- 启用后会检测 `deepseek harness.exe`、`dsh.exe` 等进程，并从 `%USERPROFILE%\.dsh` 下的会话缓存与 zstd 压缩事件帧中提取当前阶段、工具、模型、token 用量，以及可选的状态文件信息。
- 收起时显示状态点、阶段短词与 token 数；展开后显示输入 / 输出 / 缓存 token、会话成本、余额（仅 `official` / `web` 鉴权模式）和模型 / 工具。
- 也支持通过状态文件 `%LOCALAPPDATA%\WinIslandPlus\dsh-status.json`（首选）或 `%USERPROFILE%\.dsh\winisland-status.json`（备选）写入自定义阶段、成本与余额；超过 120 秒未更新时回退到自动探测结果。可在设置中关闭探测。
- 字段约定与可选的 `scripts\dsh-status.ps1` 写入器见 [docs/dsh-status.md](docs/dsh-status.md)。

### AI 剩余额度

在设置的「AI 状态岛」中将「折叠显示」设为「额度 (5h/周)」，即可查看 5 小时和一周两个周期的**剩余百分比**。切换到其他折叠模式后，展开卡片仍可查看额度。缺失或已到重置时间但尚未更新的值显示为 `--`。

| 服务 | 额度来源 | 正常刷新间隔 |
| --- | --- | --- |
| Codex（ChatGPT 登录） | 用本地登录凭据查询 Codex 账户额度，两次查询之间可用更新的会话记录补充 | 30 秒 |
| Antigravity | 从本机运行中的 Hub 读取 Gemini 和 Claude/GPT 两组额度。折叠时按最近会话模型选择，无法识别时优先显示 Gemini，展开可查看两组 | 1 分钟 |
| Claude Code | 用本地 Claude OAuth 登录凭据查询账户的 5 小时和整周额度 | 5 分钟 |

Grok Build、WorkBuddy CN、Trae CN 和 Qoder CN 也有独立开关。它们提供的数据不同，折叠栏会区分账户剩余额度和已用积分。

| 客户端 | 可显示的数据 |
| --- | --- |
| Grok Build（Cursor） | 最近会话状态、模型和上下文。每 2 分钟用 Cursor 登录凭据查询本期套餐剩余比例。只有明确为 5 小时或 7 天的周期才归入对应窗口 |
| WorkBuddy CN | 工具、模型、输入和输出、缓存命中、上下文与最近会话已用积分 |
| Trae CN | 任务状态、模型、工具与最近一轮已用积分 |
| Qoder CN | 工具、模型、上下文占比、最近会话已用积分和客户端提供的 token 计数 |

仅在启用对应工具并检测到它活跃时查询。Codex、Claude 和 Grok Build 的 HTTPS 请求优先使用 `HTTPS_PROXY`，未设置时读取 Windows 手动代理。Antigravity 直接连接本机，需要客户端支持 `RetrieveUserQuotaSummary`。三个国内版客户端只读取本机会话数据。遇到账户接口不可用或客户端未提供额度时，展开卡片会标明缺失信息。空间不足时，系统优先将较久未活动的状态岛收为图标，仍可单击展开。详见[状态文件与数据来源](docs/dsh-status.md)。

### 窗口与系统集成

- **原生无框窗口**：透明、置顶、不抢焦点（`WS_EX_NOACTIVATE`）、不占用任务栏；通过 `SetWindowRgn` 为岛体裁剪圆角区域，岛外区域点击穿透。
- **单实例**：重复启动会唤出已运行实例的设置窗口。
- **托盘**：托盘左键打开设置，菜单提供「打开设置」「刷新歌词」「退出 WinIslandPlus」。
- **设置窗口**：跟随系统明暗主题的分组卡片界面，支持即时预览、取消回滚、拖动落位、逐首偏移校准、歌词刷新与开机启动开关。
- **开机启动**：写入当前用户 `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` 的 `WinIslandPlus` 项，携带 `--autostart` 参数，无需管理员权限。
- **右键处理**：岛体与设置窗口内不弹出右键菜单，避免误触。

## 使用

### 直接运行（免安装）

运行 `release\WinIslandPlus-MyGo.exe` 即可。首次运行会在 `%LOCALAPPDATA%\WinIslandPlus` 下创建配置与缓存目录。开机启动会指向当前程序路径，请先确定程序存放位置。

### 图形化安装 / 卸载

运行 `release\WinIslandPlus-Setup.exe` 打开原生安装向导：

- 可自定义安装目录（默认 `%LOCALAPPDATA%\Programs\WinIslandPlus`），无需管理员权限；
- 可选创建开始菜单 / 桌面快捷方式、开机自动启动、安装完成后立即启动；
- 安装时写入当前用户卸载信息（可在 Windows「已安装的应用」中看到）并复制出 `Uninstall.exe`；
- 卸载时可选择同时删除 `%LOCALAPPDATA%\WinIslandPlus` 下的配置与缓存。

### 脚本安装 / 卸载

```powershell
# 安装到当前用户目录（先运行 scripts\build-release.ps1）
powershell -ExecutionPolicy Bypass -File scripts\install.ps1
powershell -ExecutionPolicy Bypass -File scripts\install.ps1 -AutoStart

# 卸载（默认保留配置）
powershell -ExecutionPolicy Bypass -File scripts\uninstall.ps1
powershell -ExecutionPolicy Bypass -File scripts\uninstall.ps1 -RemoveSettings
```

### 鼠标操作

| 操作 | 效果 |
| --- | --- |
| 单击媒体胶囊 / 圆形媒体岛 | 展开为媒体控制卡片 |
| 单击状态岛胶囊 | 展开为 DeepSeek Harness 信息卡 |
| 再次单击已展开的岛体或卡片空白处 | 收起 |
| 点击岛外任意位置 | 收起 |
| 拖动进度条 | 跳转播放位置（播放器不支持跳转时忽略） |
| 点击上一首 / 播放暂停 / 下一首 | 发送对应媒体控制命令 |
| 设置窗口打开期间按住岛体拖动 | 移动到自定义位置（松手后随配置保存生效） |
| 托盘左键 / 托盘菜单 | 打开设置 / 刷新歌词 / 退出 |

## 配置与数据

- 配置文件：`%LOCALAPPDATA%\WinIslandPlus\settings-mygo.json`
- 本地歌词目录：`%LOCALAPPDATA%\WinIslandPlus\lyrics`、`%LOCALAPPDATA%\WinIslandPlus-MyGo\lyrics`
- 歌词缓存：`%LOCALAPPDATA%\WinIslandPlus\cache\`
- Harness 状态文件：`%LOCALAPPDATA%\WinIslandPlus\dsh-status.json`（备选 `%USERPROFILE%\.dsh\winisland-status.json`）
- 开机启动：`HKCU\Software\Microsoft\Windows\CurrentVersion\Run` 下的 `WinIslandPlus`（旧配置中的开关不会被采信）

兼容旧版配置：仅在原生配置尚未创建时读取旧版 `settings.json` 和 `lyrics-offsets.json` 中可识别的设置。

## 开发与发布

环境要求：Windows x64、Go 1.27.3（发布脚本以 `CGO_ENABLED=0` 构建）。

```powershell
# 直接开发运行
go run .

# 开发运行辅助脚本（构建到 release\WinIslandPlus-dev.exe 并启动）
powershell -ExecutionPolicy Bypass -File scripts\run-dev.ps1
powershell -ExecutionPolicy Bypass -File scripts\run-dev.ps1 -Settings
powershell -ExecutionPolicy Bypass -File scripts\run-dev.ps1 -Check

# 检查原生窗口、Page=nil 和 SMTC 媒体会话
go run . --check

# 启动后直接打开设置窗口
go run . --settings

# 运行测试
go test ./...
```

发布脚本 `scripts\build-release.ps1` 会依次执行：

1. 以 `CGO_ENABLED=0` 构建 Windows x64 产物；
2. 必要时通过 `github.com/akavel/rsrc` 由 `assets\icon.ico` 生成 `icon_windows_amd64.syso`（加 `-RefreshIcon` 强制重新生成）；
3. 运行 `go test ./...` 与 `go vet ./...`；
4. 构建 `release\WinIslandPlus-MyGo.exe`（`-trimpath -ldflags '-s -w -H windowsgui'`）；
5. 将主程序、`assets\icon.png` 和图标资源暂存到 `cmd\setup\payload`；
6. 以 `setup_bundle` 标签构建图形化安装/卸载程序 `release\WinIslandPlus-Setup.exe`。

```powershell
# 构建绿色版与安装包
powershell -ExecutionPolicy Bypass -File scripts\build-release.ps1

# 强制刷新图标资源后构建
powershell -ExecutionPolicy Bypass -File scripts\build-release.ps1 -RefreshIcon

# 重新生成图标源文件 assets\app-icon.png
powershell -ExecutionPolicy Bypass -File scripts\make-icon.ps1

# 截图辅助工具（用于视觉验收）
powershell -ExecutionPolicy Bypass -File scripts\shot.ps1
```

> `cmd\setup\payload` 下的主程序、`icon.png` 与 `cmd\setup` 下的 `.syso` 资源均由构建脚本生成，不纳入版本控制。`smoke_test.go` 中的媒体冒烟测试需要设置环境变量 `WINISLAND_SMTC_TEST=1` 且在交互式 Windows 会话中运行。

### 项目结构

| 路径 | 说明 |
| --- | --- |
| `main.go` | 应用入口、单实例、托盘、窗口生命周期与歌词调度 |
| `island.go` | 灵动岛绘制：胶囊、展开卡片、歌词、频谱、进度环、控制按钮 |
| `media_windows.go` | WinRT SMTC 媒体会话读取、封面解码与播放控制 |
| `lyrics.go` | 歌词解析、本地检索、网易云 / QQ / LRCLIB 在线匹配与缓存 |
| `harness_windows.go` | DeepSeek Harness 进程探测、状态文件与会话事件流解析、状态岛绘制 |
| `placement.go` | 双岛布局计算、展开/收起补间目标、窗口区域更新 |
| `window_windows.go` | 窗口样式、DPI 适配、圆角裁剪与鼠标位置辅助 |
| `settings_windows.go` | 设置窗口、配置读写、开机启动与旧配置迁移 |
| `migration.go` | 旧版 `settings.json` / `lyrics-offsets.json` 兼容读取 |
| `cmd/setup` | 原生图形化安装 / 卸载程序（安装包模板） |
| `scripts` | 构建、开发运行、安装卸载、图标生成与截图脚本 |
| `docs` | 截图、[DeepSeek Harness 状态文档](docs/dsh-status.md) 与 [MyGo 后续开发设想](docs/mygo.md) |

## 致谢

- [MyGo](https://github.com/egoist/mygo)：本项目的原生窗口、控件绘制、托盘与对话框能力均基于 MyGo。
- [TaskbarLyrics](https://github.com/ANYNC/TaskbarLyrics)：歌词系统的交互设计与实现思路参考了该项目，感谢作者 ANYNC 的开源分享。
- 以及 `golang.org/x/sys`、`golang.org/x/image`、`golang.org/x/text`、`github.com/klauspost/compress/zstd` 等 Go 生态依赖。

## 许可

本项目采用 [MIT License](LICENSE)。
