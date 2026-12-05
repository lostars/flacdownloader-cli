# Flac Downloader CLI

面向终端的 Flac Downloader 客户端，使用 Go 和 Bubble Tea。支持 Qobuz 曲目与专辑、TIDAL 曲目、Deezer 成品队列及站点榜单。

## 启动

下载对应系统和架构的发布包，解压后运行 `./flacdownloader`。Windows 使用 `.\flacdownloader.exe`。可用 `--config /path/to/config.yaml` 指定配置文件。

首次启动时，粘贴在普通浏览器完成站点验证后取得的 `fd_sp`。按 Esc 可以先浏览曲目。在非输入界面按 `u` 更新凭证，首页按 `d` 设置下载目录。各页面都可按 `q` 或 `Ctrl+C` 退出，输入框可粘贴包含 `q` 的文本。顶部显示凭证的有效期和站点返回的剩余解析额度。站点明确拒绝凭证后，任务留在队列等待。粘贴新凭证并按 Enter 后，后台继续处理当前曲目。Cloudflare 验证和普通 HTTP 拒绝会在对应任务的详情中显示。

`flacdownloader-cli` 需要网站存在 `localStorage` 的 `fd_sp` 凭证。
或者自行配置 [CloudflareBypassForScraping](https://github.com/sarperavci/CloudflareBypassForScraping) 服务。

在主页选择音乐来源，输入关键词或粘贴链接，选定曲目和音质。选中行中的长文字会自动滚动，窄终端可按左右方向键查看其余列。专辑详情默认全选，空格切换当前曲目，`a` 全选或清空。确认音质后加入后台队列，每次确认算一条任务，专辑内的所选曲目按配置间隔启动。下载期间可以继续搜索和选曲。

按 `Tab` 从任意页面打开或关闭下载队列。选中任务后按 `x` 取消，按 `r` 重试已取消或失败的任务。取消保留已有暂存文件，重试时按资源校验结果续传。遇到同名文件时，在队列中选中对应任务并按 Enter，默认跳过，也可以确认覆盖。队列保留本次 CLI 会话的任务状态，关闭程序后可重新提交歌曲或专辑，以读取磁盘上的恢复记录。

## 配置

默认配置位置为 `$XDG_CONFIG_HOME/flacdownloader/config.yaml`，未设置绝对 XDG 路径时使用 `~/.config/flacdownloader/config.yaml`。首次启动时，如果该位置只有旧版 `config.json`，CLI 会读取已有设置，并在下次保存时写入 `config.yaml`。显式指定 `--config` 指向 `.json` 文件时，继续按 JSON 读写。下载恢复记录默认位于 `$XDG_STATE_HOME/flacdownloader/downloads`，回退至 `~/.local/state/flacdownloader/downloads`。

可将完整样例复制到默认配置位置，也可用 `--config /path/to/config.yaml` 指定副本位置。默认下载目录 `./downloads` 相对于启动目录。[配置文件样例](config.example.yaml)

样例中的 `fd_sp` 为空，CLI 在保存凭证时写入该字段。`album_track_interval_ms` 控制同一专辑相邻曲目启动的最短间隔，默认 1200 毫秒。设为 0 可取消这段额外等待，通用请求间隔 `request_interval_ms` 仍然生效，默认 1000 毫秒。

FlacDownloader 域名及其子域名的音频下载受 `site_download_concurrency` 限制，直连其他流媒体域名受 `source_download_concurrency` 限制，两项独立配置，默认各为 2，最小值都为 1。队列顶部的「站点 0/2 · 源站 0/2」显示两类正在请求的音频连接数及各自上限。代理、队列成品和跳转到站点域名的下载都使用站点名额。专辑在队列中占一条，曲目可以同时下载，并与其他任务共享这两类名额。

站点返回 HTTP 429 时，后台按 `Retry-After` 等待并重试，也可在队列中取消等待。传输断开时，只有服务器确认同一资源和字节范围才会续写。队列提交结果不明时，界面会显示恢复记录路径并暂停重复提交。

## 开发

使用 Go 1.26 或更新版本。

```sh
make dev
make run
make check
make ci
make release VERSION=v0.1.0
```

`make dev` 准备依赖并构建当前平台。`make check` 离线测试站点端点、续传、配置和标签，并运行 `go vet`。`make ci` 额外交叉编译 Linux、macOS、Windows 的 amd64 与 arm64。发布打包使用 POSIX shell、`tar`、`zip` 与系统 SHA-256 工具。推送 tag 时，GitHub Actions 使用同一套 Make 规则生成发布包及 `SHA256SUMS`。
