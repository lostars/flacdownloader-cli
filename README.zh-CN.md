# Flac Downloader CLI

[English](README.md) | 简体中文

面向终端的 Flac Downloader 客户端，使用 Go 和 Bubble Tea v2 构建。支持 Qobuz 单曲与专辑、TIDAL 单曲与专辑、Deezer 直链与队列下载，以及按区域/来源分类的站点榜单。

## 功能特性

- **多平台搜索与链接直达**：支持 **Qobuz**、**TIDAL**、**Deezer** 的关键词搜索与**无视当前搜索模式的单曲/专辑链接自动识别**，内置按区域和源站分类的**站点榜单**（`Ctrl+T`），结果页支持原地切源重搜（`Ctrl+S` / `S`）与最多 10 层的无网络 `Esc` 导航栈。
- **自适应终端界面**：自动适配窗口比例与浅色/深色终端主题；宽屏提供左侧列表 + 右侧元数据与封面预览分栏，窄屏自动切为单栏；音质选择、快捷键说明与退出确认均采用统一的浮层弹窗样式。
- **终端专辑封面预览**：自动探测并按优先级使用 Kitty Graphics（Ghostty / Kitty）、iTerm2 内联图像（`OSC 1337`，iTerm2 / WezTerm / 支持图形的 Termux）或 Sixel（`DA1` 自动探测，支持 SSH 远程识别与真彩色升级）渲染高清封面；不支持图形协议的终端在封面位置显示本地化文字提示，避免低清字符马赛克。
- **元数据与高清封面回写**：自动写入 FLAC Vorbis Comments / MP3 ID3v2 标签并嵌入封面（Qobuz 使用 `_org.jpg` 原图；TIDAL 下载时自动按 `origin.jpg` → `1280x1280.jpg` → `640x640.jpg` 升级；Deezer 使用 `cover_xl`）。
- **可续传后台队列**：站点与源站下载并发独立限流、专辑曲目启动间隔控制、HTTP 429 `Retry-After` 自动等待、同名文件冲突处理（跳过/覆盖）以及跨会话磁盘恢复记录。
- **中英文多语言**：遵循 GNU gettext 规则读取系统环境变量（基础 locale 按 `LC_ALL` → `LC_MESSAGES` → `LANG`，非 `C`/`POSIX` 时 `LANGUAGE` 列表优先），中文环境（`zh*`）显示简体中文，其余环境默认英文。
- **Android / Termux 原生兼容**：`CGO_ENABLED=0` 静态编译的 `linux-arm64` 二进制可直接通过 Android `dnsproxyd` 解析系统 DNS，并自动加载 Termux / Android 系统根证书。

## 快速开始

下载对应操作系统和架构的发布包，解压后运行：

```sh
./flacdownloader                                            # 进入交互式 TUI
./flacdownloader <track_or_album_url> [-q flac_cd] [-o dir] # 命令行非交互直下
```

Windows 使用：

```powershell
.\flacdownloader.exe
```

### 命令行参数

| 参数 | 说明 |
| :--- | :--- |
| `<track_or_album_url>` | 可选的 Qobuz / TIDAL / Deezer 单曲或专辑链接，传入后直接非交互下载 |
| `-q`, `--quality <policy>` | 直下模式音质策略（`max`、`flac_high`、`flac_cd`、`mp3_320`、`mp3_128`；默认取 `prefer_policy` 或 `max`） |
| `-o`, `--output <dir>` | 直下模式保存目录（覆盖配置中的 `output_dir`） |
| `--overwrite` | 直下模式遇到同名文件直接覆盖（默认跳过，不交互询问） |
| `--config <path>` | 指定 YAML 配置文件路径 |
| `-d`, `--debug` | 启用调试模式（顶部显示完整 `fd_sp` 有效期倒计时、剩余解析额度及封面调试状态；未配 Bypass 时普通模式也会在顶部精简常驻展示） |
| `--version` | 输出版本号并退出 |

## 凭证配置

下载功能需要以下任一方式：
1. 在配置文件中填入从网站浏览器 `localStorage` 获取的 `fd_sp` 凭证；**或**
2. 自行部署 [CloudflareBypassForScraping](https://github.com/sarperavci/CloudflareBypassForScraping) 服务（配置 `cf_bypass_for_scraping_server` 及可选的 `cf_bypass_for_scraping_server_token`），在 `fd_sp` 过期或剩余额度归零时按需自动刷新并写回配置。

若站点拒绝凭证，受影响的任务会暂停在下载队列中，不打断前台浏览；Cloudflare 验证或普通 HTTP 错误会展示在任务详情区。

## 快捷键

### 首页与搜索

| 快捷键 | 功能 |
| :--- | :--- |
| `Enter` | 执行搜索，或无视当前模式自动直达解析粘贴的单曲/专辑链接 |
| `Ctrl+S` | 打开/关闭来源切换列表（支持 `1`–`6` 数字直选） |
| `Ctrl+T` | 打开站点榜单 |
| `↑` / `↓` | 浏览持久化的最近搜索历史（最多 20 条，支持按当前输入前缀过滤；高亮历史时按 `Ctrl+D` 删除该条） |
| `Ctrl+W` / `Ctrl+K` / `Alt+B` / `Alt+F` | 输入框 Readline 编辑：删前一词 / 删至行尾 / 按词左右跳转（同支持 `Ctrl+A`/`E`/`U`/`D` 及词级方向键） |
| `Esc` | 关闭来源列表 / 清空输入 / 返回上一页（空首页再按退出） |

### 列表、专辑详情与弹窗

| 快捷键 | 功能 |
| :--- | :--- |
| `↑` / `↓` / `j` / `k` | 上下移动（`gg` / `G` 跳首末行，`Ctrl+u` / `Ctrl+d` 半页翻动，`PgUp` / `PgDn`，`Home` / `End`） |
| `Enter` | 打开专辑详情，或弹出音质选择弹窗（单曲/榜单多选时弹出 5 档统一音质框） |
| `Shift+Enter` / `d` | 配置了 `prefer_policy` 时在单曲/专辑搜索列表、榜单及专辑详情页直接按偏好音质入队（支持多选批量入队） |
| `h` / `l` / `←` / `→` / `[` / `]` | 搜索结果上一页/下一页；榜单页切换区域/源 |
| `Ctrl+S` / `S` | 搜索结果页原地弹出切源框，切源或切换单曲/专辑模式后携带当前关键词自动重搜 |
| `gb` / `ga` / `gh` | 搜曲目所属专辑（不支持专辑搜索的源提示不支持）/ 搜同艺人 / 清空导航栈一键回首页 |
| `y` | 复制当前曲目或专辑的源站链接（基于 OSC 52，支持 SSH 穿透） |
| `1`–`9` | 榜单页直切分类；音质弹窗内数字直选并入队 |
| `/` | 当前列表页内实时筛选 |
| `i` | 窄终端无法显示右侧预览栏时，打开独立的曲目/专辑详情页（按 `i` / `Esc` 返回） |
| `Space` / `v` / `a` / `u` | 单曲列表、榜单与专辑页：勾选并下移 / 区间框选 / 全选切换 / 清空选择 |

### 下载队列与全局

| 快捷键 | 功能 |
| :--- | :--- |
| `Tab` | 从任意界面打开/关闭下载队列（后台触发同名冲突时前台自动 Toast 提醒） |
| `Enter` | 处理队列中的同名文件冲突（`s` 跳过 / `o` 覆盖 / `S` 当前任务全部跳过 / `O` 当前任务全部覆盖） |
| `y` / `o` | 复制任务已保存路径（OSC 52）/ 在系统文件管理器定位已保存文件（SSH 或无桌面环境自动提示按 `y`） |
| `x` / `r` / `R` | 取消任务（保留暂存文件以便续传）/ 重试当前任务 / 一键重试全部失败或已取消任务 |
| `Backspace` / `Delete` / `c` | 删除选中任务（弹窗确认，未完成清理临时文件，不动已下音频）/ 免弹窗一键清空所有已完成任务（Toast 反馈） |
| `Ctrl+R` | 热重载 `config.yaml`（实时生效偏好音质、请求间隔、下载并发等，并自动续跑等待凭证的任务） |
| `s` | 跳转搜索页面并清空导航栈（非输入页面生效） |
| `?` | 打开快捷键说明弹窗 |
| `Esc` | 关闭弹窗 / 清除筛选 / 取消加载 / 按导航栈逐层返回上一页（最多 10 层，瞬时还原光标与榜单） |
| `q` / `Ctrl+C` | 退出程序（等待停止下载时再次按 `Ctrl+C` 可强制退出） |

## 配置文件

默认路径遵循 XDG 规范：
- **配置文件**：`$XDG_CONFIG_HOME/flacdownloader/config.yaml`（未设置时回退至 `~/.config/flacdownloader/config.yaml`）。未指定 `--config` 且默认位置尚无配置文件时，启动会自动生成一份默认配置（`output_dir: ~/Music`）。
- **恢复记录**：`$XDG_STATE_HOME/flacdownloader/downloads`（回退至 `~/.local/state/flacdownloader/downloads`）；交互模式启动时自动异步清理超过 30 天且未加锁的陈旧断点文件
- **持久化状态**：`$XDG_STATE_HOME/flacdownloader/state.json`（可扩展版本化 JSON，保存最近 20 条搜索历史与下载任务列表）

完整样例见 [config.example.yaml](internal/config/config.example.yaml)。

| 配置项 | 默认值 | 说明 |
| :--- | :--- | :--- |
| `fd_sp` | `""` | 站点下载凭证，自动刷新后会写回该字段 |
| `cf_bypass_for_scraping_server` | `""` | 可选的 CloudflareBypassForScraping 服务地址 |
| `cf_bypass_for_scraping_server_token` | `""` | 可选的验证服务鉴权 Token |
| `output_dir` | `~/Music` | 下载目录（支持 `~` 表示用户主目录；相对路径以启动 CLI 的目录为基准） |
| `prefer_policy` | `""` | 偏好音质策略（`max`、`flac_high`、`flac_cd`、`mp3_320`、`mp3_128`），不可用时自动降级到最接近可用音质 |
| `track_template` | `%artist - %title` | 单曲命名模板（可用变量 `%artist`、`%title`、`%track`、`%album`、`%year`） |
| `album_template` | `%artist - %album/%track. %artist - %title` | 专辑目录与文件名模板（`/` 分隔文件夹；`%track`/`%title` 仅限文件名） |
| `request_interval_ms` | `300` | 对源站 FlacDownloader API 请求之间的最小间隔，仅保护站点 API（毫秒，设 `0` 关闭） |
| `download_concurrency` | `2` | 最大同时下载曲目数（最小值 `1`） |

## 开发与构建

需要 Go 1.27 或更新版本。

```sh
make dev                    # 下载依赖并构建当前平台二进制
make run                    # 本地构建并运行
make check                  # 运行离线单元测试与 go vet
make lint                   # 运行 golangci-lint 静态检查
make ci                     # check + 交叉编译（linux/darwin/windows，amd64/arm64）
make release VERSION=v0.1.0 # 生成发布压缩包与 SHA256SUMS
```

`make check` 会离线验证站点接口、断点续传、标签与封面写入、Android DNS/证书适配及 TUI 交互流程。推送 tag 时，GitHub Actions 复用同一套 Make 规则自动产出各平台发布包、`SHA256SUMS` 以及自上个版本以来的提交变更日志。
