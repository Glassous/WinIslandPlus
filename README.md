# WinIslandPlus

面向 Windows 11 的原生桌面灵动岛，使用 Go 与 [MyGo](https://github.com/egoist/mygo) 实现界面、窗口与系统集成。它既是系统媒体控制器（SMTC），也是多个 AI 编程工具的状态、额度与审批中心：单个可执行文件即可运行，不依赖 WebView2、浏览器运行时或前端构建链。

<p align="center">
  <img src="docs/island-pill.png" width="49%" alt="胶囊态：屏幕顶部居中的黑色胶囊" />
  <img src="docs/island-expanded.png" width="49%" alt="展开态：媒体控制卡片" />
</p>

## 功能

### 媒体灵动岛与歌词

- **媒体感知**：通过系统 SMTC（`GlobalSystemMediaTransportControlsSessionManager`）读取任意播放器的标题、艺术家、专辑、封面、播放状态、播放速率和进度，不依赖特定播放器。播放中优先选择正在播放的会话，并在切歌、播放器元数据短暂缺失时做平滑处理。
- **胶囊态**：左侧显示封面（无封面时以频谱占位），右侧可选三种样式：
  - **歌词**：显示当前句并随句子长度对称伸展；
  - **频谱**：播放时跳动、暂停时静止；
  - **进度环**：从 12 点方向随播放进度绕行一圈。
- **展开态**：圆角深色卡片，包含封面、标题、歌手、当前歌词与下一句（带底部渐隐羽化）、已播/剩余时间、可拖动的进度条，以及上一首 / 播放暂停 / 下一首按钮；按钮带悬停与按压反馈，播放/暂停带过渡动画。
- **封面氛围光**：从专辑封面提取调色板，展开时叠加模糊封面底纹、多色 Oklab 径向光晕、对比度遮罩、斜向光泽与像素级圆角描边；播放时缓慢流动，暂停时静止，并随封面切换平滑过渡。
- **位置与尺寸**：支持顶部居中（默认）、左上角、右上角、底部居中，以及设置窗口打开期间拖动岛体自定义落位（跨显示器记录锚点）；胶囊宽度可在设置中调节（60–96，默认 68）。
- **歌词系统**：
  - 支持 LRC（含单行多时间标签与 `[offset]` 偏移）和网易云 YRC 逐字歌词，统一解析为「行 + 逐字时间」结构，可开关逐字高亮。
  - 本地优先：按 `曲名`、`歌手 - 曲名` 或 `曲名 - 歌手` 匹配 `%LOCALAPPDATA%\WinIslandPlus\lyrics` 与 `%LOCALAPPDATA%\WinIslandPlus-MyGo\lyrics` 中的 `.lrc`、`.yrc`、`.txt` 文件；非 UTF-8 文件会尝试按 GB18030 解码。
  - 在线匹配：启用后并发查询**网易云音乐**、**QQ 音乐**与 **LRCLIB**，按曲名、歌手、时长综合评分择优，优先采用带逐字时间的歌词；未命中时短时间内自动重试两次。
  - 缓存与偏移：解析结果缓存至 `%LOCALAPPDATA%\WinIslandPlus\cache\`；设置与托盘提供「刷新歌词」跳过缓存重新检索。支持「播放器偏移」和「本曲偏移」两级 ±5 秒校准（±100 ms 步进，正值提前、负值延后，点击数值归零）。

> 歌词系统的交互与实现思路参考了 [TaskbarLyrics](https://github.com/ANYNC/TaskbarLyrics)，感谢原作者的开源分享。

### 实时字幕

在「设置 → 实时字幕」选择 Windows 11 原生字幕、本地 Whisper 或兼容 OpenAI 的语音识别接口。点击字幕可以暂停、复制、查看最近的句子或切换译文。

- 展开字幕岛，左侧可在「自动、中文、英语、日语、韩语」之间切换。自动识别时，中文默认显示简体，英文保持原文。切换语言从下一段音频生效，无需重新加载本地模型。原生引擎的识别语言由 Windows 管理。
- 右侧「简体、繁体、原样」切换中文原文的显示方式，同时更新当前字幕、历史和复制内容。点击字形会回到原文视图，译文仍按翻译设置中的目标语言显示。

- 本地模型在连续语音约 0.8 秒时开始识别，随后约每 0.6 秒修订当前句。默认静音 320 毫秒或累计 2.4 秒时定稿。实际显示还需加上推理耗时，预览文字可能随上下文修正。
- 启用字幕后，抖音等视频窗口处于前台时，即使播放器没有提供标题，媒体岛也能保留。没有可控的系统媒体会话时，请在播放器内操作。离开视频窗口后，默认在无媒体且无新字幕 8 秒后隐藏。
- 本地模型使用系统输出音频。选择 API 识别时，应用会把系统音频分片发给配置的服务。启用翻译会把字幕文本发给翻译服务。本地模型的预览不会逐次请求翻译。音乐来源的隐藏规则只影响显示。

### 多 AI 状态岛

程序同时监视多个 AI 编程工具，每个活跃工具在胶囊行拥有独立胶囊，可与媒体岛并排显示；同一时间只展开一个卡片，其余胶囊留在胶囊行。可在设置「AI 状态岛」中逐个开关，默认全部开启。

| 工具（界面名） | 数据来源 | 可选状态文件 | 额度 / 其他能力 |
| --- | --- | --- | --- |
| DeepSeek Harness（DSH） | 检测 `deepseek harness.exe` / `dsh.exe`，解析 `%USERPROFILE%\.dsh` 下 zstd 压缩会话事件流与 cost-meter 账本 | `%LOCALAPPDATA%\WinIslandPlus\dsh-status.json`（备用 `%USERPROFILE%\.dsh\winisland-status.json`） | 会话成本与余额（仅 `official`/`web` 鉴权模式）；可用 `scripts\dsh-status.ps1` 补充状态 |
| Codex（ChatGPT Work） | `%CODEX_HOME%`（默认 `%USERPROFILE%\.codex`）下 `sessions\YYYY\MM\DD\rollout-*.jsonl`，并用 `state_5.sqlite` 补全会话标题、分支、子代理数 | `codex-status.json` | 5h/周额度（本地 `auth.json` 每 30 秒查询，也可由会话内 rate_limits 事件补充） |
| Antigravity（AGY） | `%USERPROFILE%\.gemini\antigravity\brain\*\.system_generated\logs\transcript.jsonl`（含 `antigravity-cli`） | `antigravity-status.json` | 从本机 Hub 读取 Gemini 与 Claude/GPT 两组 5h/周额度；支持「追问」与终端续聊 |
| Claude Code | `%CLAUDE_CONFIG_DIR%`（默认 `%USERPROFILE%\.claude`）下 `projects\*\*.jsonl` | `claude-status.json` | 用本地 OAuth 凭据查询账户 5h/周额度（5 分钟）；会话成本（USD）、轮次、上下文、耗时、增删行数 |
| Grok Build（Cursor） | `%APPDATA%\Cursor\User\globalStorage\state.vscdb` 与 `%USERPROFILE%\.grok\agent-host-daemon` | `cursor-status.json` | 最近会话状态、模型、上下文。使用 Grok CLI 登录后，每 2 分钟查询订阅的周额度或本期额度 |
| WorkBuddy CN | `%USERPROFILE%\.workbuddy\projects\*\*.jsonl` 与 `workbuddy.db` | `workbuddy-status.json` | 工具、模型、输入/输出/缓存 token、上下文、最近会话已用积分 |
| WorkBuddy Code CN | `%USERPROFILE%\.codebuddy\projects\*\*.jsonl` 与 `codebuddy.db` | `codebuddy-status.json` | 会话状态、模型、token、待审改动与安全提示 |
| Trae CN | `%APPDATA%\Trae CN\logs\*\window*\renderer.log` | `trae-status.json` | 任务状态、模型、工具、最近一轮已用积分 |
| Qoder CN | `%USERPROFILE%\.qoder-cn\projects\*\*.jsonl`，并读取 `%USERPROFILE%\.qoder-cn\tasks\<会话>\*.json` | `qoder-status.json` | 工具、模型、上下文占比、已用积分、待办完成进度 |
| OpenCode | `%USERPROFILE%\.local\share\opencode\opencode.db`（兼容 `session` / `session_v2` 表） | `opencode-status.json` | 多会话、待办、后台任务、增删行数、成本，可经本地 OpenCode 服务「追问」 |
| ZCode | `%USERPROFILE%\.zcode\cli\db\db.sqlite` 与 `%USERPROFILE%\.zcode\v2\tasks-index.sqlite` | `zcode-status.json` | 会话状态、模型、token、耗时、首字延迟、重试、后台流程/自动化/闲时队列 |

> 状态文件可只覆盖部分字段；文件更新时间超过 120 秒会被忽略，回落到自动探测。字段契约见 [docs/dsh-status.md](docs/dsh-status.md)。

Grok Build 新版桌面端可配合 [官方 Grok CLI](https://docs.grok.com/build/overview) 获取订阅额度。在 CLI 运行 `grok login`，使用和桌面端相同的账户。登录完成后可通过 Grok Build 卡片上的「刷额度」立即查询。CLI 凭据过期时，由官方 CLI 更新登录会话。

- **阶段识别**：统一为 `idle` / `thinking` / `tool` / `waiting` / `error` / `retrying` / `compacting` / `done`，用颜色状态点、边框脉冲与短词展示；超过 2 分钟的 `done` 或超过 5 分钟的活动状态自动回落为空闲。日志解析比较当前活跃阶段后，按「等待确认 > 出错 > 工具 > 重试 / 压缩 > 思考 > 完成」优先选择主会话。
- **折叠显示**：五种样式可在设置中切换：
  - **状态与用量**：图标 + 状态点 + 阶段短词 + 紧凑 token 数 + 徽标（`!N` 等待数、`!` 异常、`×N` 会话数）；
  - **上下文长度**：直接显示上下文用量（如 `12k/128k` 或百分比）；
  - **额度 (5h/周)**：显示两个周期剩余百分比；缺少额度的桌面客户端回落到本期剩余、已用积分或工具名；
  - **简化额度**：仅图标 + 额度环；
  - **精简图标**：只显示 48px 图标，等待 / 出错 / 重试时仍带脉冲提示点。
- **额度环**：同时有两种额度时上/下半环分别表示 5 小时与每周剩余，只有一种时显示整圆；余量偏低时由薄荷色过渡到橙、红。桌面客户端支持「本期剩余」单值环。
- **展开卡片**：显示输入 / 输出 / 缓存 token、上下文、分组额度（Antigravity 同时展示 Gemini 与 Claude/GPT 两组及另一组）、会话成本与余额、模型、当前工具、会话标题、工作目录、Git 分支、推理强度 / 权限模式、待办、子代理、后台任务、压缩次数、耗时、首字延迟、增删行数、缓存命中率等可用信息；底部工具栏按来源提供：
  - **跳转**：优先按工作目录名匹配并前置对应进程的可见窗口，失败时回退到应用深链；开启「优先深链直达会话」后 Codex 优先用 `codex://threads/<id>`；
  - **目录**：在资源管理器中打开会话工作目录；
  - **复制**：复制一行摘要（工具、会话、状态、模型、目录、token、额度、成本、会话 ID）；
  - **刷额度**：立即重新查询 Codex / Antigravity / Claude / Grok Build 额度；
  - **追问**：打开快捷追问浮动输入框；
  - **会话 N**：多会话时展开下拉列表（最多 4 行），可手动切换该工具展示的会话；
  - **忽略**：关闭当前等待 / 错误 / 完成提醒，直到同一会话出现更新的状态。
  - 有实时待审批请求时显示倒计时横幅与 **允许 / 拒绝 / 原窗口** 按钮。
- **多会话与拥挤处理**：Codex、Antigravity、Claude 当前保留最近 5 个会话池并汇总活跃 / 等待 / 出错数；Claude 在最近 2 分钟无进程但会话文件有新写入时仍视为活跃；胶囊行超宽时按活跃度优先保留，将其余胶囊收窄为 48px 图标，仍可单击展开。
- **隐私处理**：所有展示摘要都会压缩空白、截断长度，并将 `Bearer` 令牌、`sk-*`、`ghp_*` 等密钥以及 `token` / `password` / `secret` / `authorization` 字段替换为 `***`。

### 实时审批联动（Hook Bridge，可选）

- 启用后在本机 `127.0.0.1` 随机端口启动 HTTP 服务，使用每次启动随机生成的 Bearer Token 鉴权；端口、Token 与 PID 写入 `%LOCALAPPDATA%\WinIslandPlus\bridge.json` 供同程序的 Hook 中继进程读取。
- 在设置「实时审批联动（可选）」中可一键接入 / 卸载以下工具（写入前生成 `.winisland.bak` 备份，卸载时只移除包含 `--hook-relay --source <id>` 标记的项）：

  | 工具 | 接入文件 | 说明 |
  | --- | --- | --- |
  | Claude Code | `~\.claude\settings.json`（尊重 `CLAUDE_CONFIG_DIR`） | 岛内允许 / 拒绝、事件提醒与工具阶段联动 |
  | Codex | `~\.codex\hooks.json`（尊重 `CODEX_HOME`） | 接入后需在 Codex 内运行 `/hooks` 确认一次 |
  | Cursor (Grok Build) | `~\.cursor\hooks.json` | 命令执行前允许 / 拒绝 |
  | Qoder CN | `~\.qoder-cn\settings.json` | 岛内允许 / 拒绝与完成提醒 |
  | WorkBuddy Code CN | `~\.codebuddy\settings.json` | 岛内允许 / 拒绝与完成提醒 |
  | Antigravity | `~\.gemini\config\hooks.json` | 仅实时状态与提醒，不替代原生弹窗，也没有岛内审批按钮 |

- **事件联动**：`PreToolUse` / `beforeShellExecution` → 工具，`PostToolUse` → 思考，`Stop` / `stop` → 完成，`Notification`（含 permission / approval）→ 等待确认，`beforeSubmitPrompt` / `UserPromptSubmit` / `SessionStart` → 思考，`SessionEnd` → 空闲。实时 Hook 状态有效 120 秒，并优先于日志解析结果。
- **审批语义**：`PermissionRequest` / `beforeShellExecution` 挂起等待用户在岛内选择，决定以对应工具的 Hook 协议写回标准输出。**超时、客户端断开或点击「原窗口」一律返回 `fallback` 交回原工具确认，绝不自动放行**；程序未运行时 Hook 中继直接以 0 退出，让工具回落到原生提示。
- **开关与超时**：「启用实时审批服务」默认开启；审批超时可在设置中调节（15–120 秒，默认 60 秒，实际取超时设置与请求自带 `timeout_ms` 中较小值）。

### 提醒、通知与快捷追问

- **状态提醒**：等待确认（最高优先级）、运行出错、以及持续运行至少 4 秒后完成的任务会产生提醒；初始接入时若已在等待确认也会提醒。
- **自动展开与收起**：开启「通知/待确认自动展开」后，新提醒会把对应 AI 卡片展开一段时间（默认 25 秒，可在 5–120 秒调节；出错最多 16 秒，完成最多 8 秒），且不抢占焦点；超时后自动收起。已有待审批请求或用户正在操作时不会打断。
- **系统通知**：可选「Windows 系统通知」（由 MyGo 发送）与「轻提示音」（系统提示音），点击系统通知也会展开对应卡片。
- **快捷追问**：在展开卡片点「追问」打开贴近主岛的独立可激活小窗，回车或点「发送」即可向当前会话追加指令。支持：
  - **OpenCode**：通过本地 OpenCode 服务 API 发送；端口 / 密码读取 `OPENCODE_SERVER_PORT`、`OPENCODE_SERVER_PASSWORD` 或 `~\.config\opencode\service.json`，默认 `127.0.0.1:4096`；
  - **Claude Code**：调用 `claude [-p --resume <session>]`；
  - **Codex**：调用 `codex exec [resume <session>]`；
  - **Antigravity**：调用 `agy [-p --conversation <session>]`（需已安装 CLI）。
  - 小窗还提供「终端续聊」：在新终端窗口中执行 `claude --resume`、`codex resume`、`agy --conversation` 或 `opencode <目录>`，并切换到会话工作目录。
- **今日统计**：设置「今日统计」汇总当日各工具的累计 token、轮次、审批次数、异常次数与美元 / 人民币成本（按会话增量累计，跨天自动归零，支持「清零」），数据保存在 `daily-stats.json`。

### 窗口与系统集成

- **原生无框窗口**：透明、置顶、不抢焦点（`WS_EX_NOACTIVATE`）、不占用任务栏；移除 DWM 边框，使用 `SetWindowRgn` 为每个岛体裁剪圆角区域，岛外区域完全点击穿透；按窗口 DPI 缩放裁剪区域。
- **单实例**：通过 `Local\WinIslandPlus-Native-Show` 事件检测；重复启动会唤出已运行实例的设置窗口（开机启动触发的重复启动除外）。
- **托盘**：左键打开设置，菜单提供「打开设置」「刷新歌词」「刷新 AI 额度」「退出 WinIslandPlus」。
- **设置窗口**：跟随系统明暗主题的分组卡片界面（常规与外观、AI 状态岛、通知与交互、实时审批联动、今日统计、交互行为、歌词设置）。大多数外观与布局改动即时预览，点「取消」回滚，点「保存」以原子写入提交；支持拖动落位、逐首偏移校准、刷新歌词与开机启动开关。Hook 接入 / 卸载与今日统计清零即时生效。
- **开机启动**：写入当前用户 `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` 的 `WinIslandPlus` 项，值为 `"<程序路径>" --autostart`，无需管理员权限；保存时会检查 `StartupApproved\Run`，若启动项被任务管理器禁用会给出提示。
- **交互细节**：岛体与设置窗口内不弹出右键菜单；展开时点击岛外或再次点击岛体 / 卡片空白处即可收起；暂停播放时可按设置自动收起，空闲自动收起时长可调（2–60 秒，默认 8 秒）；没有媒体时默认仍显示媒体胶囊，也可关闭让它自动隐藏。等待审批或正在拖动时不会自动收起。
- **拖动落位**：仅设置窗口打开期间允许拖动岛体，松手写入「自定义」位置（多显示器下记录对应屏幕与相对锚点），随「保存」生效。

## 使用

### 直接运行（免安装）

运行 `release\WinIslandPlus-MyGo.exe` 即可。首次运行会在 `%LOCALAPPDATA%\WinIslandPlus` 下创建配置与缓存目录。开机启动会指向当前程序路径，请先确定程序存放位置。

命令行参数：

| 参数 | 说明 |
| --- | --- |
| `--settings` | 启动后直接打开设置窗口 |
| `--check` | 不进入常驻模式，校验原生窗口、无 WebView 页面与 SMTC 可用性后退出 |
| `--autostart` | 供开机启动注册表项使用 |
| `--hook-relay --source <id> --event <name>` | 内部 Hook 中继模式，读取标准输入事件并转发给本机桥接服务 |

### 图形化安装 / 卸载

运行 `release\WinIslandPlus-Setup.exe` 打开原生安装向导：

- 可自定义安装目录（默认 `%LOCALAPPDATA%\Programs\WinIslandPlus`），无需管理员权限；检测到已安装版本时显示覆盖更新并替换旧程序，会先关闭正在运行的 WinIslandPlus；
- 可选创建开始菜单 / 桌面快捷方式、开机自动启动、安装完成后立即启动；
- 写入当前用户卸载信息 `HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\WinIslandPlus`，并复制出 `Uninstall.exe`；
- 卸载时可选择同时删除 `%LOCALAPPDATA%\WinIslandPlus` 下的全部配置与缓存；关闭后自动清理卸载程序与空目录。卸载程序也支持 `--quiet` 静默卸载。

### 脚本安装 / 卸载

```powershell
# 安装到当前用户目录（先运行 scripts\build-release.ps1）
powershell -ExecutionPolicy Bypass -File scripts\install.ps1
powershell -ExecutionPolicy Bypass -File scripts\install.ps1 -AutoStart
powershell -ExecutionPolicy Bypass -File scripts\install.ps1 -NoLaunch

# 卸载（默认保留配置）
powershell -ExecutionPolicy Bypass -File scripts\uninstall.ps1
powershell -ExecutionPolicy Bypass -File scripts\uninstall.ps1 -RemoveSettings
```

脚本会检查并提示先退出正在运行的实例；`-RemoveSettings` 会删除 `settings-mygo.json`。

### 鼠标与卡片操作

| 操作 | 效果 |
| --- | --- |
| 单击媒体胶囊 / 圆形媒体岛 | 展开为媒体控制卡片 |
| 单击任一 AI 状态胶囊 | 展开对应工具的状态卡片（再次单击或展开其他胶囊会切换） |
| 再次单击已展开的岛体或卡片空白处 | 收起 |
| 点击岛外任意位置 | 收起 |
| 拖动媒体进度条 | 跳转播放位置（播放器不支持跳转时忽略） |
| 点击上一首 / 播放暂停 / 下一首 | 发送对应媒体控制命令 |
| 展开卡片中的「跳转 / 目录 / 复制 / 刷额度 / 追问 / 会话 / 忽略」 | 执行对应操作（按工具能力显示） |
| 待审批横幅中的「允许 / 拒绝 / 原窗口」 | 回传审批决定或交回原窗口确认 |
| 快捷追问输入框中回车 | 发送指令给当前会话 |
| 设置窗口打开期间按住岛体拖动 | 移动到自定义位置（保存后生效） |
| 托盘左键 / 托盘菜单 | 打开设置 / 刷新歌词 / 刷新 AI 额度 / 退出 |

## 配置与数据

- 配置文件：`%LOCALAPPDATA%\WinIslandPlus\settings-mygo.json`
- 本地歌词目录：`%LOCALAPPDATA%\WinIslandPlus\lyrics`、`%LOCALAPPDATA%\WinIslandPlus-MyGo\lyrics`
- 歌词缓存：`%LOCALAPPDATA%\WinIslandPlus\cache\`
- AI 状态覆盖文件：`%LOCALAPPDATA%\WinIslandPlus\<source>-status.json`（`dsh` 另支持 `%USERPROFILE%\.dsh\winisland-status.json`）
- Hook 桥接信息：`%LOCALAPPDATA%\WinIslandPlus\bridge.json`
- 今日统计：`%LOCALAPPDATA%\WinIslandPlus\daily-stats.json`
- 开机启动：`HKCU\Software\Microsoft\Windows\CurrentVersion\Run` 下的 `WinIslandPlus`（旧配置中的开关不会被采信）
- 图形化安装卸载信息：`HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\WinIslandPlus`

兼容旧版配置：仅在原生配置尚未创建时读取旧版 `settings.json` 和 `lyrics-offsets.json` 中可识别的设置与逐曲偏移。

## 开发与发布

环境要求：Windows x64、Go 1.27.3（发布脚本以 `CGO_ENABLED=0` 构建，SQLite 通过系统 `winsqlite3.dll` 只读访问）。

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

1. 校验目标为 `windows/amd64` 并设置 `CGO_ENABLED=0`；
2. 必要时（或指定 `-RefreshIcon` 时）通过 `github.com/akavel/rsrc` 由 `assets\icon.ico` 生成 `icon_windows_amd64.syso`；
3. 运行 `go test ./...` 与 `go vet ./...`；
4. 构建 `release\WinIslandPlus-MyGo.exe`（`-trimpath -ldflags '-s -w -H windowsgui'`）；
5. 将主程序（重命名为 `WinIslandPlus.exe`）、`assets\icon.png` 与 `.syso` 暂存到 `cmd\setup\payload` / `cmd\setup`；
6. 校验并带 `setup_bundle` 标签构建图形化安装/卸载程序 `release\WinIslandPlus-Setup.exe`。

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

> `cmd\setup\payload` 下的主程序与 `icon.png`、`cmd\setup` 下的 `.syso`、`release` 下的产物均由脚本生成，不纳入版本控制。部分集成测试需显式开启：`WINISLAND_SMTC_TEST=1`（交互式会话下的媒体冒烟）、`WINISLAND_DESKTOP_TEST=1`（读取本机桌面客户端会话）、`WINISLAND_QUOTA_TEST=1`（使用已登录的 Codex 与本机 Antigravity Hub 验证额度）。

### 项目结构

| 路径 | 说明 |
| --- | --- |
| `main.go` | 应用入口与命令行参数、单实例、托盘、可见性、落位、歌词调度与媒体事件接收 |
| `island.go` | 媒体灵动岛绘制、鼠标命中与手势、AI 卡片按钮事件分发、氛围光绘制 |
| `palette.go` | 专辑封面调色板提取、氛围底纹生成与明暗过渡、光晕相位推进 |
| `placement.go` | 多岛布局计算、拥挤时胶囊收窄、展开/收起目标、拖动落位、窗口区域更新 |
| `window_windows.go` | DPI 处理、`WS_EX_NOACTIVATE`、DWM 边框移除、`SetWindowRgn` 裁剪与鼠标位置判断 |
| `media_windows.go` | WinRT SMTC 媒体会话读取、封面解码与播放控制（纯 COM vtable 调用） |
| `lyrics.go` | LRC / YRC 解析、本地检索、网易云 / QQ / LRCLIB 在线匹配与缓存 |
| `migration.go` | 旧版 `settings.json` / `lyrics-offsets.json` 兼容读取与偏移键 |
| `settings_windows.go` | 配置结构、加载校验、原子保存、开机启动与设置窗口界面 |
| `agents_windows.go` | Codex / Antigravity / Claude 会话日志解析、JSONL 增量读取、会话摘要与主会话选择 |
| `desktop_agents_windows.go` | 桌面客户端注册表与 WorkBuddy / WorkBuddy Code / Qoder / Trae 会话读取 |
| `harness_windows.go` | 统一状态模型、状态文件合并、DSH zstd 会话解析、监视循环、额度调度、提醒评估、AI 胶囊与卡片绘制 |
| `grok_windows.go` | Cursor / Grok Build 会话状态与本期额度 |
| `opencode_windows.go` | OpenCode SQLite 会话读取与本地服务「追问」/ 权限回复客户端 |
| `zcode_windows.go` | ZCode SQLite 会话、用量与后台任务读取 |
| `sqlite_windows.go` | 通过 `winsqlite3.dll` 只读查询 SQLite（兼容 WAL，无需 CGO） |
| `quota_windows.go` | 额度模型、Codex / Claude 额度请求、轮询缓存与退避策略 |
| `quota_antigravity_windows.go` | Antigravity Hub 守护进程发现与配额汇总解析 |
| `quota_proxy_windows.go` | 额度请求的 HTTPS 代理解析（环境变量与 Windows 手动代理） |
| `hook_bridge_windows.go` | 本机 Hook HTTP 桥接、待审批队列、`--hook-relay` 中继与事件阶段归一化 |
| `hook_install_windows.go` | 各工具 Hook 配置的接入 / 卸载与备份 |
| `notify_windows.go` | 提醒引擎、自动展开/收起、系统通知与提示音、今日统计 |
| `quick_prompt_windows.go` | 快捷追问浮窗、CLI / OpenCode 服务分发与终端续聊 |
| `actions_windows.go` | 摘要脱敏与格式化、进程/窗口聚焦、应用深链、打开目录与剪贴板 |
| `cmd/setup` | 原生图形化安装 / 卸载程序（安装包模板） |
| `scripts` | 构建发布、开发运行、脚本安装卸载、图标生成、截图与 DSH 状态写入脚本 |
| `docs` | 截图、[状态文件与数据来源](docs/dsh-status.md) 与 [MyGo 后续开发设想](docs/mygo.md) |

## 致谢

- [MyGo](https://github.com/egoist/mygo)：本项目的原生窗口、控件绘制、托盘、对话框与系统通知能力均基于 MyGo。
- [TaskbarLyrics](https://github.com/ANYNC/TaskbarLyrics)：歌词系统的交互设计与实现思路参考了该项目，感谢作者 ANYNC 的开源分享。
- 以及 `github.com/ebitengine/purego`、`github.com/klauspost/compress/zstd`、`golang.org/x/sys`、`golang.org/x/image`、`golang.org/x/net`、`golang.org/x/text` 等 Go 生态依赖。

## 许可

本项目采用 [MIT License](LICENSE)。
