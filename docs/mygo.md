# MyGo 后续开发设想

## Android 风格小窗

| 目标 | 难度 | Windows 实现 |
| --- | --- | --- |
| 自有小组件 | 低至中 | 原生无框窗口，拖动、吸边、缩放、收纳。仅需要输入时才激活 |
| 交互网页 | 中 | 独立 MyGo 网页窗口或内嵌 WebView2。网页内容本身需要浏览器引擎。隔离远程页面和主程序 IPC，不向它暴露系统命令 |
| 其他应用实时预览 | 中 | [DWM 缩略图](https://learn.microsoft.com/en-us/windows/win32/dwm/thumbnail-ovw) 显示动态画面。点击激活原窗口，缩略图本身不接管应用输入 |
| 直接操作第三方应用 | 高 | 先让原窗口单独浮动，保存并恢复其位置和置顶状态。跨进程 [SetParent](https://learn.microsoft.com/en-us/windows/win32/api/winuser/nf-winuser-setparent) 会遇到 DPI 模式、焦点、样式和生命周期问题，需逐软件适配 |

建议第一版做自有原生卡片、可交互网页和应用预览。需要输入的内容使用独立可激活窗口，主岛继续保持不抢焦点。不要把任意第三方应用可缩放、可输入地嵌入作为第一版兼容承诺。
