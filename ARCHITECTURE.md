# Flac Downloader CLI 架构与设计文档

本文档基于当前仓库源码整理，系统说明项目的**代码结构**、**程序入口与核心调用链**，以及**分层抽象与设计理念**。

---

## 1. 代码结构

项目采用 Go 标准 `cmd/` + `internal/` 纯 CLI 工程结构，除命令行入口外所有模块均收口在 `internal/` 下，不对外暴露公共库 API。依赖方向为严格的有向无环图（DAG），总计 8 个内部包 + 1 个命令行入口包。

### 1.1 目录树

```text
flacdownloader/
├── cmd/flacdownloader/          # 可执行程序入口（TUI 模式 + 命令行直下模式）
│   ├── main.go                  # 参数入口、配置初始化、TUI / CLI 分流
│   ├── cli.go                   # 参数重排解析、直链解析、并发队列调度与 TTY 进度渲染
│   └── cli_test.go
├── internal/
│   ├── ui/                      # Bubble Tea v2 交互式终端界面（Elm 架构）
│   │   ├── model.go             # Model 核心状态、New/Init/Update、凭证与时钟管理
│   │   ├── startup.go           # 启动异步任务抽象（维护状态、配置检查、陈旧断点清理、状态持久化）
│   │   ├── keys.go              # 按键路由、文本编辑、搜索历史、筛选/框选、快速下载
│   │   ├── catalog.go           # 搜索、翻页缓存、榜单切换、专辑/曲目加载状态机
│   │   ├── worker.go            # TUI 队列事件桥接与冲突/退出生命周期适配（核心调度委托给 download.Scheduler）
│   │   ├── view.go              # 顶栏/底栏/状态栏/主视图组装与浮层叠加
│   │   ├── query_view.go        # 首页与全局搜索框渲染、来源选择器、搜索历史展示
│   │   ├── queue_view.go        # 下载队列按键、表格与详情渲染
│   │   ├── preview.go           # 右侧预览卡片、统一浮层弹窗（音质/冲突/退出/帮助）
│   │   ├── table.go             # 自适应列宽表格排版与长文本滚动跑马灯
│   │   ├── cover_art.go         # Kitty / iTerm2 / Sixel 终端封面协议探测、图片缩放与解码缓存
│   │   ├── cover_sixel.go       # 零依赖 256 色中位切分量化与 RLE Sixel 编码器
│   │   ├── cover_sync.go        # 封面防抖、邻项预取、Kitty 图形生命周期清理
│   │   ├── layout.go            # 响应式断点布局（宽屏分栏 / 窄屏单栏 / 紧凑模式）
│   │   ├── theme.go             # 浅色/深色/NO_COLOR 终端主题与 ANSI 样式封装
│   │   ├── winsize_unix.go      # Unix TIOCGWINSZ 像素尺寸探测（计算字符宽高比）
│   │   ├── winsize_windows.go   # Windows 字符宽高比回退实现
│   │   ├── reveal.go            # 队列页本地文件定位入口、SSH/无桌面检测与 Windows 命令行构造
│   │   └── reveal_{darwin,windows,other}.go # 跨平台文件管理器唤起（open -R / explorer /select / xdg-open）
│   ├── download/                # 下载引擎（共享调度、直链解析、传输、断点续传、解密、命名、安全发布）
│   │   ├── scheduler.go         # 无 UI 依赖单线程宿主驱动并发调度器（429 按站点/音源隔离、凭证刷新、错误分类、速率采样）
│   │   ├── batch.go             # 非交互批处理驱动 RunBatch（CLI 复用同一调度器内核）
│   │   ├── resolve.go           # 直链 URL 解析为下载任务集 ResolveDirectURL（Qobuz / TIDAL / Deezer）
│   │   ├── manager.go           # 单曲下载生命周期编排、直链/队列回退、封面下载与保存
│   │   ├── transfer.go          # Range 断点续传、ETag/If-Range 校验、checkpoint 持久化
│   │   ├── names.go             # 模板变量替换（%artist/%title/%track/%album/%year）与跨平台文件名清洗
│   │   ├── publish.go           # 同名冲突确认、TOCTOU 二次校验与原子发布流程
│   │   ├── publish_{darwin,linux,windows,other,unix}.go  # OS 级防覆盖原子重命名与无硬链接文件系统（exFAT/SMB）同目录回退
│   │   ├── lock_{unix,windows}.go             # 跨进程非阻塞文件锁，防止多实例写同一任务
│   │   ├── cover_cache.go       # 进程内并发去重封面缓存（singleflight 语义 + TIDAL 分辨率升级）
│   │   ├── deezer_crypt.go      # Deezer 音频流分块 Blowfish 解密实现
│   │   └── cleanup.go           # 超过 30 天且未加锁的陈旧断点文件清理
│   ├── site/                    # FlacDownloader 站点与多流媒体源协议客户端
│   │   ├── client.go            # HTTP 客户端、主机级限流预算、/prepare 凭证管理、Bypass 刷新与可达性探针
│   │   ├── media_transport.go   # 自定义 RoundTripper：统一 download_concurrency 并发槽位与 429 冷却调度
│   │   ├── catalog.go           # Qobuz / TIDAL / Deezer 搜索、直链解析、专辑详情、音质列表、站点榜单
│   │   ├── delivery.go          # 直链资源申请、队列提交与轮询、CDN 封面直连与站点代理回退
│   │   └── types.go             # 领域模型（Source/Track/Album/Format）、跨平台音质档位匹配 SelectFormat
│   ├── metadata/                # 纯 Go 无外部依赖的音频标签与封面写入器
│   │   ├── tag.go               # 音频格式魔数探测、JPEG/PNG 完整性校验、统一 Tag 入口
│   │   ├── flac.go              # FLAC Vorbis Comments 与 PICTURE block 重写
│   │   └── mp3.go               # MP3 ID3v2.3 / ID3v2.4 标签与 APIC 封面重写
│   ├── config/                  # 配置与可扩展状态持久化
│   │   ├── config.go            # XDG 路径定位、配置校验、~ 路径展开、fd_sp 过期解析、默认模板自动生成
│   │   ├── config.example.yaml  # 默认配置单一真相源（由 config.go 通过 //go:embed 私有嵌入）
│   │   ├── yaml.go              # 基于 yaml.Node AST 的保注释局部更新写回
│   │   └── state.go             # 版本化 JSON 状态文件（state.json，持久化最近 20 条搜索历史与下载队列任务）
│   ├── netenv/                  # 静态二进制网络环境兼容（Android / Termux）
│   │   ├── init_linux.go        # Linux/Android 启动探测 dnsproxyd 与系统/Termux CA 证书
│   │   ├── init_other.go        # 非 Linux 平台空实现
│   │   ├── dnsproxy.go          # 适配 Android netd dnsproxyd 的自定义 net.Conn 封装
│   │   └── certs.go             # Termux / Android APEX / System / User 证书路径解析逻辑
│   ├── replace/                 # 跨平台原子替换文件原语
│   │   ├── replace_unix.go      # POSIX rename
│   │   └── replace_windows.go   # Windows MoveFileEx(REPLACE_EXISTING)
│   └── i18n/                    # 零依赖中英双语国际化
│       └── i18n.go              # GNU gettext 语言探测（非 C/POSIX 下 LANGUAGE 优先，基础 locale 按 LC_ALL > LC_MESSAGES > LANG）与本地化错误
├── Makefile                     # 构建、测试、交叉编译与发布打包规则
└── README.md / README.zh-CN.md  # 中英文使用文档
```

### 1.2 包依赖关系

```mermaid
flowchart TD
    CMD["cmd/flacdownloader"] --> UI["internal/ui"]
    CMD --> DL["internal/download"]
    CMD --> SITE["internal/site"]
    CMD --> CFG["internal/config"]
    CMD --> NET["internal/netenv"]
    CMD --> I18N["internal/i18n"]

    UI --> DL
    UI --> SITE
    UI --> CFG
    UI --> META["internal/metadata"]
    UI --> I18N

    DL --> SITE
    DL --> CFG
    DL --> META
    DL --> REP["internal/replace"]
    DL --> I18N

    SITE --> CFG
    SITE --> I18N

    CFG --> REP
    CFG --> I18N

    META --> SITE
    META --> I18N
```

- **底层叶子包**：`internal/i18n`、`internal/replace`、`internal/netenv` 不依赖任何业务包。
- **核心边界清晰**：`internal/download` 完全不依赖 `internal/ui`，因此 TUI 与非交互 CLI 模式可以零改动复用同一套下载引擎。

---

## 2. 程序入口与核心调用链

### 2.1 程序入口与启动分流

唯一入口在 [`cmd/flacdownloader/main.go`](cmd/flacdownloader/main.go)：

```mermaid
flowchart TD
    Start["main()"] --> Parse["parseCLI(os.Args[1:])<br/>reorderArgs 支持 URL 前后混排参数"]
    Parse --> Ver{"--version?"}
    Ver -- Yes --> PrintVer["打印版本号并退出"]
    Ver -- No --> Run["run(opts)"]
    Run --> NetEnv["netenv.Init()<br/>Linux/Android 探测 dnsproxyd 与 CA 根证书"]
    NetEnv --> Locate["config.Locate(opts.configPath)"]
    Locate --> Ensure{"未传 --config?"}
    Ensure -- Yes --> GenCfg["config.EnsureDefault(paths.Config)<br/>不存在时写入嵌入的 config.example.yaml"]
    Ensure -- No --> LoadCfg["paths.LoadConfig()<br/>加载并校验 YAML 配置"]
    GenCfg --> LoadCfg
    LoadCfg --> Client["site.NewWithDownloadLimit(...)<br/>初始化 HTTP/Media 客户端与并发下载槽位"]
    Client --> Mode{"传入位置参数 URL?"}
    Mode -- "Yes (CLI 直下模式)" --> Direct["signal.NotifyContext<br/>runDirectDownload(...)"]
    Mode -- "No (交互 TUI 模式)" --> TUI["ui.New(...) -> SetDebug<br/>tea.NewProgram(model).Run()"]
```

### 2.2 交互式 TUI 启动与事件循环

进入 `tea.NewProgram(model).Run()` 后，Bubble Tea 按照 **Init → Update → View** 循环驱动：

1. **初始化 (`Model.New` & `Model.Init`)**
   - `ui.New()`：解析 `fd_sp` 本地有效期、从 `$XDG_STATE_HOME/flacdownloader/state.json` 加载最近 20 条搜索历史、初始化封面两级缓存（原始字节缓存 `download.CoverCache` + 解码/PNG 缓存 `previewArtCache`）。
   - `Model.Init()` 通过 [`startup.go`](internal/ui/startup.go) 的 `runStartupTasks()` 并发派发所有启动异步任务，不阻塞首页输入：
     - `maintenance` → `site.Client.Maintenance()` 检查站点维护公告。
     - `config-check` → 若配置了 `cf_bypass_for_scraping_server` 则调用 `Client.CheckBypass()`（`GET /health`，不触发业务接口）；否则本地调用 `config.Expiry()` 校验 `fd_sp` 合法性与过期时间；**仅异常时在底部栏警告提醒**。
     - `stale-checkpoints` → 异步调用 `download.CleanStaleCheckpoints()` 清理超过 30 天且未加锁的陈旧 `.json`/`.lock` 文件。
     - 同时发起 `tea.RequestBackgroundColor`（深浅主题适配）与 `tea.RequestTerminalVersion`（`XTVERSION` 识别 Ghostty/Kitty 及 SSH 真彩色升级）。

2. **浏览、搜索与封面预览调用链**
   ```text
   按键输入 (keys.go: Model.key)
     ├── 首页/搜索页提交 -> submit()
     │     ├── recordSearchHistory() -> persistState() (异步原子写 state.json；前缀历史过滤 + Ctrl+D 单条删除)
     │     └── search() -> load() -> site.ClassifyURL() 自动分流直链或 SearchWithLimit / SearchAlbums
     │           └── finishLoad() -> 切页 + syncActiveCover(false)
     ├── 页面跳转与导航栈 (keys.go / catalog.go)
     │     ├── 结果页 Ctrl+S/S 原地切源重搜、gb 搜所属专辑、ga 搜同艺人、专辑列表 Enter 进详情
     │     │     └── 仅在加载成功后压入有界 navStack（最多 10 层）；Esc 零请求弹栈还原光标/榜单，gh/s 清空栈
     │     └── 全局 Ctrl+R -> reloadConfig() 异步热重载 config.yaml，动态更新并发/间隔并自动续跑 StateNeedsGrant 任务
     ├── 列表移动 (j/k/h/l/[/]/翻页/切榜) -> 更新 cursor
     │     └── activeCoverURL() 变化 -> syncActiveCover(true)
     │           ├── 命中内存缓存 -> 立即 syncCoverRender()
     │           └── 未命中 -> 60ms coverDebounce -> fetchCover() + prefetchNeighborCovers()
     │                 └── loadPreviewArt() -> site.Client.PreviewCover() (4 个白名单图片 CDN 直连，绕过站点默认 300ms 限流)
     │                       └── coverLoaded -> syncCoverRender() (Kitty PNG / iTerm2 OSC 1337 / Sixel 渲染)
     ├── 窄屏按 i -> 切入独立 detailPage 整页渲染右侧栏，拉宽自动退回；y (OSC 52) 复制链接/路径；队列 o 定位本地文件
     └── 触发下载：
           ├── Enter -> selectTrack / selectMarkedTracks (多选统一 5 档音质框) / selectAlbumTracks -> openFormatModal() -> confirmFormat() -> enqueue() / enqueueBatchTracks()
           └── Shift+Enter / d (配置 prefer_policy 时) -> quickDownload()
                 ├── 单曲/多选曲目/专辑详情 -> SelectFormat() -> enqueue() / enqueueBatchTracks()
                 └── 专辑搜索列表 -> fetchAlbum() -> loaded{enqueueAlbum: true} -> SelectFormat() -> enqueue()
   ```

3. **后台下载队列调度调用链 (`internal/ui/worker.go` -> `internal/download/scheduler.go`)**
   ```text
   Model.enqueue() -> download.Scheduler.AddJob()
     └── startQueued() -> download.Scheduler.Dispatch()
           ├── 检查 GrantRejected、429 站点/音源隔离冷却与 download_concurrency 上限
           ├── TaskRunning() 归一化输出目录并去重在途任务
           └── 启动 goroutine -> download.Manager.Download(ctx, task, observer)
                 ├── Progress 事件 -> workerEvent -> Scheduler.HandleEvent()
                 │     ├── 新 fd_sp -> TryRefreshGrant() -> SetGrant() + ResumeWithGrant() -> TUI persistConfig()
                 │     └── 实时累加 SpeedMeter 字节，由 statusTick 计算全局速率
                 ├── Overwrite 冲突 -> 按 Job.ConflictPolicy 批量处理或携带 Reply channel 上报 UI 弹窗
                 └── 完成/错误 -> ClassifyError() 统一流转终态 / 旧凭证重排 / 429 冷却（定时 queueWake 唤醒）
   ```

### 2.3 命令行非交互直下调用链 (`cmd/flacdownloader/cli.go` -> `internal/download/{resolve,batch,scheduler}.go`)

```text
runDirectDownload(ctx, client, cfg, paths, opts, out)
  ├── 解析参数优先级：-o 覆盖 cfg.OutputDir；-q 覆盖 cfg.PreferPolicy（均空默认 max）
  ├── download.ResolveDirectURL()
  │     ├── Qobuz / TIDAL 专辑 URL -> Client.AlbumWithFormats() -> AvailableTracks() -> SelectFormat()
  │     └── Qobuz / TIDAL / Deezer 单曲 URL -> Resolve() -> Formats() -> SelectFormat()
  └── download.NewScheduler() + download.RunBatch(ctx, sched, opts.overwrite, hooks)
        ├── 复用与 TUI 完全一致的并发槽位、429 站点/音源隔离冷却、旧凭证重排、速率采样与路径归一化
        ├── 非交互冲突策略按 --overwrite 决定（默认跳过不交互），新 fd_sp 通过回调写回配置
        └── 进度输出：
              ├── TTY 终端 -> 250ms 定时 + 状态变更原位刷新队列摘要、速率与在途曲目进度
              └── 非 TTY 管道 -> 逐行输出简洁状态日志（DONE / SKIPPED / FAILED）
```

### 2.4 单曲下载引擎内部调用链 (`internal/download/manager.go`)

```mermaid
sequenceDiagram
    participant Caller as TUI Worker / CLI Runner
    participant Mgr as download.Manager
    participant Site as site.Client
    participant FS as os.Root / StateDir
    participant Meta as internal/metadata

    Caller->>Mgr: Download(ctx, task, observer)
    Mgr->>FS: ExpandPath -> MkdirAll -> os.OpenRoot(output)
    Mgr->>FS: 打开 stateDir/<key>.lock（SHA-256 前 16 字节 / 32 位 hex）并加非阻塞文件锁
    Mgr->>FS: readCheckpointOrReset(<key>.json)
    opt 专辑或带模板单曲
        Mgr->>FS: confirm() 同名冲突预检（跳过已存在文件，零配额消耗）
    end
    Mgr->>Site: PrepareWithByPassServer(ctx, cfg)<br/>(串行 gate 刷新失效/耗尽的 fd_sp)
    alt 直链模式 (Qobuz / TIDAL / Deezer Direct)
        Mgr->>Site: Asset(permit, track, format)
        Mgr->>FS: ensureTarget() 实际格式/文件名变更时复检冲突
        Mgr->>Mgr: m.transfer() / transferOnce() Range 断点续传 (+ Deezer 流解密)
    else 回退队列模式 (直链失败且可重试)
        Mgr->>Site: Queue() -> 轮询 Client.Job() -> 下载产物
    end
    Mgr->>Site: CoverCache.Get() (最高清封面，TIDAL 自动升级 origin -> 1280 -> 640)
    Mgr->>Meta: Tag() 写入 FLAC Vorbis / MP3 ID3v2 与内嵌封面
    Mgr->>FS: publish() 原子提交 stage -> target (含 TOCTOU 变更复检)
    opt 专辑下载且有封面
        Mgr->>FS: saveAlbumCover() 写入专辑目录 cover.jpg / cover.png
    end
    Mgr->>FS: 清理 checkpoint 与临时文件
    Mgr-->>Caller: Result{Path, Skipped, Warning}
```

---

## 3. 抽象层与设计理念

### 3.1 分层架构

| 层级 | 对应包 | 职责边界 |
| :--- | :--- | :--- |
| **入口与表现层** | `cmd/flacdownloader`、`internal/ui` | CLI 参数解析、TTY/TUI 渲染、用户交互状态机、队列可视化与快捷键分发 |
| **应用编排层** | `internal/ui/worker.go`、`cmd/flacdownloader/cli.go`、`internal/ui/startup.go` | 多任务并发调度、429 冷却唤醒、启动异步任务编排 |
| **领域下载层** | `internal/download`、`internal/metadata` | 断点续传、模板命名与路径清洗、跨进程任务锁、音频标签/封面封装、原子文件发布 |
| **协议与传输层** | `internal/site` | 多流媒体源适配、统一音质档位映射、站点防限流间隔与并发下载槽位、`fd_sp`/Bypass 自动续期 |
| **基础设施层** | `internal/config`、`internal/netenv`、`internal/replace`、`internal/i18n` | XDG 配置与状态存储、保注释 YAML 编辑、Android/Termux 网络适配、跨平台原子替换、双语本地化 |

### 3.2 核心抽象与契约

1. **下载观察者抽象（`download.observer`）**
   - `Manager.Download` 通过极简接口 `Progress(Event)` + `Overwrite(ctx, path) (bool, error)` 与调用方解耦。
   - TUI 将其桥接为 Bubble Tea 消息与同步冲突通道；CLI 直下模式将其桥接为非交互跳过/覆盖策略与并发事件管道；单测直接注入内存 `listener`。
2. **统一并发控制与源站 API 限流保护（`mediaTransport` + `request_interval_ms`）**
   - 面向用户只暴露单一并发旋钮 `download_concurrency` 与源站 API 保护间隔 `request_interval_ms`（默认 `300ms`，允许 `0` 关闭）。
   - `request_interval_ms` 仅作用于 FlacDownloader 站点 API（`jsonOnce`），不阻塞音频文件下载流与第三方 CDN；`site.mediaTransport` 按 `download_concurrency` 控制同时进行的音频流数，且在**获取槽位之前先等待 429 冷却**，防止被限流域名占死槽位。
3. **串行凭证续期门控（`Client.prepareGate`）**
   - 多曲目并发下载遇到 `fd_sp` 过期或额度归零时，通过容量为 1 的 channel `prepareGate` 串行化 Cloudflare Turnstile 求解与 `/prepare` 续期，首个 worker 刷新后写入共享内存凭证，其余等待 worker 直接复用新凭证，避免并发重复触发耗时的 bypass 求解。
4. **可扩展的启动异步任务注册表（`startupTask`）**
   - 将 TUI 启动后所有后台检查与维护工作统一抽象为 `{name, timeout, run}` 列表（目前包含站点维护检查、Bypass/fd_sp 健康检查、30 天陈旧断点清理），统一由 `runStartupTasks()` 注入超时上下文并批量异步执行。
5. **配置单一真相源与保注释写回**
   - [`internal/config/config.example.yaml`](internal/config/config.example.yaml) 通过 Go `//go:embed` 私有嵌入到 `internal/config`，同时承担示例文档与首次启动自动生成模板，消除代码硬编码重复。
   - 自动刷新 `fd_sp` 回写配置时，[`yaml.go`](internal/config/yaml.go) 基于 `yaml.Node` AST 原位更新标量节点，完整保留用户手写的 YAML 注释与字段顺序。
6. **版本化可扩展状态存储（`AppState`）**
   - 独立于配置文件，以 `{"version": 1, "search_history": [...], "queue_jobs": [...]}` 格式原子写入 `$XDG_STATE_HOME/flacdownloader/state.json`，持久化最近 20 条搜索历史与下载队列任务（含未完成任务状态恢复、清空已完成与删除任务临时文件清理），后续扩展字段可直接增加顶层键保持向后兼容。

### 3.3 核心设计理念

- **状态机与副作用严格分离**：遵循 Bubble Tea（Elm）范式，所有网络 I/O、磁盘写入、封面解码和后台下载均封装为异步 `tea.Cmd` / goroutine，UI 状态修改只发生在单线程 `Update()` 中，天然消除数据竞争（全套单测通过 `go test -race` 验证）。
- **安全优先与原子性落盘**：
  - 使用 Go `os.Root` 将目标下载目录内的文件写入严格限制在输出子树内（`<stateDir>` 下的恢复记录与任务锁走常规 `os` 文件 API），杜绝路径穿越；
  - 下载、解密、标签重写全部在同目录 `.part`/临时文件中完成，最后通过 OS 级防覆盖重命名原语（`RENAME_EXCL` / `RENAME_NOREPLACE` / `MoveFileEx`）原子发布，并在发布阶段进行 `os.SameFile`/大小/修改时间 TOCTOU 二次校验；
  - 配置文件与状态文件以 `0600` 权限临时文件 `Sync` 后原子替换写入，保护 `fd_sp` 与 bypass token；
  - HTTP 重定向禁止跨主机携带 `X-DL-Token`/`Authorization`，Bypass 探针禁止跟随重定向防止泄露 `x-auth-token`。
- **渐进增强的终端适配**：
  - 布局按终端宽高动态切换宽屏双栏、窄屏单栏与紧凑模式，窄屏下提供独立 `detailPage`（`i`）与居中浮层弹窗，避免信息裁切；
  - 封面渲染通过 `XTVERSION` 与 `DA1` 自动在 Kitty Graphics、iTerm2（`OSC 1337`）、Sixel 与不支持图形终端的本地化文字提示之间分级适配，并通过 60ms 防抖、白名单 CDN 直连缩略图、FIFO 解码缓存和邻项预取消除快速翻页卡顿。
- **零 CGO、低依赖与离线可测性**：
  - 全项目仅 8 个直接第三方依赖（Bubble Tea v2 / Charm 终端组件 / yaml.v3 / `golang.org/x/crypto` / `golang.org/x/sys`），音频标签解析、Blowfish 解密（基于 `golang.org/x/crypto/blowfish`）、Android `dnsproxyd` 客户端与图片缩放全部纯 Go 实现，支持 `CGO_ENABLED=0` 一键静态交叉编译 6 大目标平台（含 Android/Termux `linux-arm64`）；
  - 核心网络与等待依赖均支持注入（`site.Client` 亦支持时钟注入），完整单测套件可在无外网环境下高速离线运行。
