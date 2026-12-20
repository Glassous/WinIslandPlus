# DeepSeek Harness 状态岛

启用设置中的 DeepSeek Harness 后，程序检测桌面端和 CLI 进程。运行时从用户目录下的 .dsh 会话缓存和最近的压缩事件帧提取阶段、工具、模型及用量。关闭后停止探测。

也可以使用 scripts/dsh-status.ps1 提供自定义阶段、成本和余额。原生程序只显示状态文件提供的余额。状态文件超过 120 秒未更新时，程序回到自动探测结果。

## 文件位置

按顺序探测，命中即用：

1. `%LOCALAPPDATA%\WinIslandPlus\dsh-status.json`（首选）
2. `%USERPROFILE%\.dsh\winisland-status.json`（备选，便于 dsh 插件就近写入）

文件不存在 / 判定不活跃时，岛体立即回到纯媒体行为。

## 字段

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `Version` | number | 契约版本，当前为 `1`（保留字段，岛体暂不校验） |
| `Running` | boolean | `false` 表示 dsh 已退出，岛体立刻隐藏 dsh 信息；缺省视为运行中 |
| `Stage` | string | `idle` / `thinking` / `tool` / `waiting` / `done`；未知值按 `idle` 处理 |
| `StageLabel` | string | 展示用短词（中文）；留空时岛体按 `Stage` 兜底 |
| `Model` | string | 模型名，展开卡片里显示 |
| `Provider` | string | 例如 `deepseek-official` |
| `AuthMode` | string | `official` / `web` / `api`；**只有 `official` / `web` 才显示余额** |
| `SessionId` | string | 会话 ID（只用于展示与脚本汇总） |
| `InputTokens` | number | 会话累计输入 token |
| `OutputTokens` | number | 会话累计输出 token |
| `CacheReadTokens` | number | 会话累计缓存命中 token |
| `SessionCost` | number | 会话累计成本 |
| `Currency` | string | 成本币种，缺省 `CNY` |
| `Balance` | number \| null | 账户余额；`null` 时余额整段不占位 |
| `BalanceCurrency` | string | 余额币种，缺省 `CNY` |
| `UpdatedAtMs` | number | 写入时刻（Unix 毫秒，UTC）。缺省时按写入当下的时刻处理 |

`TotalTokens` 由岛体按 `InputTokens + OutputTokens + CacheReadTokens` 计算，文件里不需要提供。

## 其他 AI 工具自动探测与状态文件

除 DeepSeek Harness 外，WinIslandPlus 也支持在设置「AI 状态岛」中独立开启或关闭以下工具：

| 工具 | 自动探测日志路径 | 可选覆盖状态文件 |
| --- | --- | --- |
| Codex（ChatGPT Work） | `%USERPROFILE%\.codex\sessions\YYYY\MM\DD\rollout-*.jsonl` | `%LOCALAPPDATA%\WinIslandPlus\codex-status.json` |
| Antigravity | `%USERPROFILE%\.gemini\antigravity\brain\*\.system_generated\logs\transcript.jsonl` | `%LOCALAPPDATA%\WinIslandPlus\antigravity-status.json` |
| Claude Code | `%USERPROFILE%\.claude\projects\*\*.jsonl` | `%LOCALAPPDATA%\WinIslandPlus\claude-status.json` |
| Grok Build（Cursor） | `%APPDATA%\Cursor\User\globalStorage\state.vscdb` 和 `%USERPROFILE%\.grok\agent-host-daemon` | `%LOCALAPPDATA%\WinIslandPlus\cursor-status.json` |
| WorkBuddy CN | `%USERPROFILE%\.workbuddy\projects\*\*.jsonl` 和 `.workbuddy\workbuddy.db` | `%LOCALAPPDATA%\WinIslandPlus\workbuddy-status.json` |
| Trae CN | `%APPDATA%\Trae CN\logs\*\window*\renderer.log` | `%LOCALAPPDATA%\WinIslandPlus\trae-status.json` |
| Qoder CN | `%USERPROFILE%\.qoder-cn\projects\*\*.jsonl` | `%LOCALAPPDATA%\WinIslandPlus\qoder-status.json` |

多个工具同时运行时，每个工具有独立的胶囊。单击胶囊展开对应卡片。空间不足时优先保留正在等待确认和执行任务的工具信息，其他胶囊可收为图标。

状态文件可以只覆盖一部分字段。可选的 `Quota5hUsed`、`QuotaWeekUsed` 分别为 5 小时和 7 天内的**已用百分比**（0–100），界面自动换算为剩余百分比。`Quota5hReset` 和 `QuotaWeekReset` 使用 Unix 秒。只提供积分消费记录时，用 `SessionCost` 和 `Currency` 表示，不能据此推算账户剩余额度。
