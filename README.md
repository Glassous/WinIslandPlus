# WinIslandPlus

Windows 11 原生桌面灵动岛。Go 和 MyGo 负责界面与窗口，直接接入 Windows 系统媒体会话，无需浏览器运行时。

## 使用

运行 `release\WinIslandPlus-MyGo.exe`。左键展开或收起，右键打开设置，也可以通过托盘操作。在设置窗口打开时拖动岛体调整位置，点保存生效。开机启动指向当前程序路径，请先确定存放位置。

- 支持播放、暂停、上下曲、进度跳转和封面显示。实际可用操作取决于播放器。
- 胶囊可选歌词、频谱和进度环。歌词支持 LRC 和网易云 YRC，播放器和单曲偏移可叠加。
- 优先读取 `%LOCALAPPDATA%\WinIslandPlus\lyrics` 中的 `歌手 - 曲名.lrc`、`曲名.lrc` 或同名 YRC。启用在线匹配后，缓存未命中时会向网易云、QQ 音乐和 LRCLIB 查询曲名和歌手。
- 支持 [DeepSeek Harness 状态岛](docs/dsh-status.md)。可在设置中停用探测。

## 配置

未创建原生配置时读取旧版 `settings.json` 和 `lyrics-offsets.json` 中可识别的设置，保存到 `%LOCALAPPDATA%\WinIslandPlus\settings-mygo.json`。自启使用当前用户注册表 Run 项 `WinIslandPlus`，不采信旧配置中的开关。

## 开发和发布

使用 Windows x64 和 Go 1.27.3。在仓库根目录运行以下命令。

```powershell
go run . --settings
.\scripts\build-release.ps1
```

发布脚本生成图标资源并构建单文件程序。可选执行 `.\scripts\install.ps1` 安装到当前用户目录，`.\scripts\uninstall.ps1` 卸载。手动运行 `go run . --check` 可检查原生窗口和媒体服务连接。
