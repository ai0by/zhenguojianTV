# 开发与构建

产品介绍见 [README](../README.md)，版本变化见 [更新日志](../CHANGELOG.md)。

## 环境

Flutter `3.47.4`、Dart `3.12+`、Go `1.24.1+`、Python `3.10+`；Android 需 JDK 17、SDK 36、NDK `28.2.13676358`。

## 本地构建

```sh
# 全站源版（真果鉴TV）
python3 scripts/build_android.py --abi arm64-v8a --all-sources
# 仅红果版（红果鉴）
python3 scripts/build_android.py --abi arm64-v8a
# 电视版（arm64-v8a + armeabi-v7a 分包，并额外产出 universal/all APK）
python3 scripts/build_android.py --tv --universal --all-sources
```

- **必须在纯英文路径下构建**（中文路径会导致工具链失败）。
- 构建时不要设 HTTP 代理；访问 GitHub 时才需要代理。
- 产物在 `dist/android/`，`SHA256SUMS.txt` 为校验清单。

## 走 Actions 构建

**Actions → Build APK → Run workflow**：

- `all_sources` 决定真果鉴TV / 红果鉴；
- `tv` 产出 arm64-v8a + armeabi-v7a 分包；
- `universal` 额外产出合并 APK（只含 ARM 两套 ABI）；
- 跑完在本次运行的 Artifacts 里下载 `apk-<run_number>.zip`。

工作流固定 Flutter `3.47.4`、Go `1.24.1`、NDK `28.2.13676358`，与本机脚本一致。

**同一个 tag 只会留最新一批附件**：0.8.20 起同一个 tag 会连发好几批（`+99` / `+100` / `+101`），而 `action-gh-release` 只上传、从不删除。发布后 `scripts/prune_release_assets.py` 会把同 tag 下 build 号更小的 `.apk` 删掉，只留当前这版的三套 ABI —— 否则 Release 页面上堆着几套同名包，手动下载的人很容易选到旧包，装完以为修复没生效。解析不出 build 号的文件（老命名 `zhenguojian-TV-v0.8.6-all.apk`、`SHA256SUMS.txt`）一律不动。客户端不受影响，`config/update.json` 本来就按 abi 只取 build 最大的。

### 出包校验

CI 会用官方工具逐个验，任何一项不过直接失败：

- `apksigner verify` — 签名（v2 必须为 true）；
- `zipalign -c 4` — 对齐；
- `aapt2 dump badging` — minSdk、versionCode 与 ABI。

打包脚本本身还有两道硬检查：通用包**只允许** ARM 两套 ABI（依赖 AAR 会带半套 `lib/x86_64/`，安装器按它校验会报「解析软件包失败」），并且通用包 versionCode 抬高 4000，避免低于 `--split-per-abi` 的 1085/2085 被判版本降级。

### 签名

签名密钥从仓库 Secret `CI_KEYSTORE_BASE64` 还原（base64 的 keystore），**缺失即构建失败**。`Verify APK` 之后还有一道 `Assert signing certificate` 硬断言：实际证书指纹必须等于预期值，不符当场终止。

历史上密钥存在 `actions/cache` 里，缓存一被清理就现造一把新的，导致 0.8.5 / 0.8.7 / 0.8.9 / 0.8.10~0.8.18 是**四把不同的证书**，跨这几版覆盖安装必然报 `INSTALL_FAILED_UPDATE_INCOMPATIBLE`。别退回 keytool 现场生成 —— 换一次签名就等于让所有老用户卸载重装。

未配置 `android/key.properties` 时，Gradle 按 `release` → `ciDebug` → `debug` 的顺序回落。

## 剧集快照（`catalog` 分支）

`Build Catalog Snapshot` 工作流把各站源的剧集目录导出、加密、提交到 `catalog` 分支。0.8.20 起分成两条路径，**定时只剩增量**：

| 触发 | cron | 模式 | 说明 |
| --- | --- | --- | --- |
| 每 6 小时 | `20 */6 * * *` | 增量 | `-pages 3` + 1 轮 + `--merge`，只翻前几页拿新剧，其余由上一轮快照按 id 补齐 |
| 手动 | 无（`workflow_dispatch`） | 全量 | `-pages 2000` + 3 轮取并集，整站重抓，清掉增量期间残留的下架剧 |

**全量故意不进 cron**：14 个站源整站翻到底、每天一轮，请求量和规律性都太显眼，容易触发对端风控。需要时去 Actions 页面手动跑一次 `mode=full` 就够了 —— 手动触发的界面上还能填 `mode`（`incremental` / `full`）、`pages`、`passes`、`sources`，`pages` / `passes` 留空按模式取默认值（3 / 2000、1 / 3）。

**定时增量绝不做全量重抓**（2026-11-10）：0.8.24 曾加过「自动补漏」—— 增量跑完后用 `fresh < old * 0.9` 找偏少的站源，单独对它们做 `-pages 2400 -categories=true` 全量重抓。但 `fresh` 是 3 页增量（每源 30~300 条）、`old` 是上一版**全量**（几千到几万条），条件恒真；实测连续多轮固定命中 10~11 个源、单轮 25~35 分钟，等于把「全量不进 cron」从后门放回来，比原来每天一次还密 4 倍。而真正残缺的源（花果 / 网果 / 伍果 / 囧次元在境外 runner 恒 403）本轮不产出 dump，压根进不了只遍历 `dump.glob('*.json')` 的补漏名单，一次也补不到；补抓偶尔整站抓空，空文件还会反过来替换掉本来正常的增量 dump。该步骤已整体移除。

增量本来就不会让快照缩水：`--merge` 按 id 补齐上一轮全量、`previous_entries()` 沿用本轮没产出的站源，`build()` 里截断 dump 也不许覆盖更全的旧数据。历史残血只能在国内机器深抓后手工提交（境外重抓多少次都是 403）。要补某个站源，手动 dispatch `mode=full` + `sources=<id>`：这条路带 3 轮并集，比原来补漏的单轮更可靠，请求量由人控制。`--merge` 下 `truncated` 标记沿用上一版 —— `-pages 3` 必然撞翻页上限，那是设计使然，不该把健康源全标成残缺，否则运维分不出谁是真残血。

**为什么全量要跑多轮**：红果的 App 分类接口每次返回的切片都不一样 —— 2026-11-02 同一天四轮分别拿到 1331 / 2803 / 3217 / 3595 条，两两交集只有 1200~2100，每轮都「看起来翻到底了」。任何单轮都不能当全站目录（用户那边本机反而比远端多就是这么来的）。并集是收敛的：2803 → 3903 → 3903，所以全量跑 3 轮、没有新增就提前收工。合并逻辑在 `scripts/merge_catalog_dumps.py`，每轮换一个 `-dir` 拿到新会话。

**翻页上限也必须给足**：`-pages 60` 会把红果截成 2868 部，而且以前是**静默**的。现在 `dumpSource` 撞到上限会打 `[warn] … 快照不完整`，工作流转成 Actions 注解，看到就该调大 `pages`。

**快照不允许比上一轮小**：全量模式如果本轮抓到的剧**上一轮全都有**（一条新剧都没有），说明接口又只吐了子集，此时保留上一轮而不是把 2000 部缩成几十部。真·缩水（有新剧、老剧下架）照旧按本轮写。

**id 是合并的唯一依据，三层都要守住**：`providerDramaID(source, sourceID)` 固定拼成 `站源:id`，所以跨站源不会撞号；`catalogdump` 翻页时按 id 去重；`build_catalog_snapshot.py` 发布前再 `dedupe_items` 收一遍（同时检查 id 前缀是否属于本文件对应的站源，串了只告警不丢数据）。客户端 `mergeNativeCatalog` 两个方向都按 id 合并。种子阶段还会校验「文件名 / 条目 source / id 前缀」三者一致，不一致的条目直接跳过并在站源卡片上留提示 —— 塞错桶比少一条难排查得多。实测线上 14 源 119219 条：id 全唯一、无空 id、无跨源撞号、前缀全对。

**id 的写法也要归一**（`normalizeProviderSourceID`）：同一个剧集在列表页 / 详情页 / 推荐位给出的 sourceID 常差一点点 —— 尾斜杠、`?` 后的追踪参数、`#` 锚点、HTML 属性带出来的引号。只要一处没归一就是两条剧，按 id 去重救不回来（id 真的不一样）。规则：去首尾空白/斜杠/引号、砍掉 `?#` 之后、站源走 `canonicalProviderSource`；**内部 `/` 保留**，**不做大小写折叠**（部分站源的 id 是 base62 / hex）。归一化必须幂等 —— 线上 119219 条 id 一条都不该被改动。`站源:` 这种只有前缀没有尾巴的 id 在导出、发布、种子三处都会被丢掉：解析不出 provider，也没有稳定的去重键。

```
index.json                    明文索引：version / generatedAt / digest / sources{file, sha256, count}
sources/<站源>.json.enc       [12 字节 nonce][AES-256-GCM 密文]
```

- 密钥 = `sha256("zhenguojianTV/catalog-snapshot/v1")`，与 `native/core/app_catalog_snapshot.go` 的 `catalogSnapshotSecret`、`scripts/build_catalog_snapshot.py` 的 `SECRET` 三处必须一致。**密钥随 APK 分发，这是混淆不是安全边界。**
- 客户端走 jsDelivr 分支引用（边缘缓存 12 小时），兜底 `gh-proxy.org` 代理 raw。`GeneratedAt` 没变就一个文件都不下载。
- **内容不变就不发新版**：nonce 由明文派生（`sha256(明文)[:12]`），密文里不写时间戳，`index.json` 用 `digest` 判断内容是否真的变了 —— 否则每轮都会产出一版「新快照」，客户端跟着重下几 MB。**增量模式同样要满足这条**，所以 `--merge` 的顺序是确定的：本轮抓到的在前（站点翻页顺序稳定），上一轮独有的按原顺序跟在后面，绝不按时间重排。
- 客户端只下载**用户启用的站源**（整份快照 14 源约 42MB，只开红果只需 4.4MB）；后来又开了别的源，下一轮会补下缺的那些。单个文件最大 11MB（网果 / 无果各 3.8 万部），所以原生侧单文件超时 90 秒、整轮 400 秒 —— 20 秒对应 550KB/s，弱网下必失败。
- **客户端只在手动触发时同步**（0.8.20）：入口是「设置 → 站源管理 → 同步远程数据源」，首页 `initState` 与 `CatalogAutoUpdater.runNow()` 都不再自动拉快照。页面上那行「远端站源数据：…」来自 `catalogSnapshotInfo` 这个只读 action（只拉 `index.json`，不下载任何站源文件）。
- **按站源同步**（0.8.20）：每张站源卡片上还有一个「同步远端」按钮（仅当远端快照里确实有这个站源时才出现），点它只传这一个站源 id 下去，原生只下载那一份文件。全量按钮和单站源按钮共用一个互斥门 —— 原生那侧要读改写状态文件，并发会把「已同步的站源」记错。
- 加密/索引由 `scripts/build_catalog_snapshot.py` 完成，导出由 `native/cmd/catalogdump` 完成；单测在 `scripts/test_build_catalog_snapshot.py` 与 `native/core/app_catalog_snapshot_test.go`。
- 分支用 `git push --force` 只保留一个提交 —— 一天要变好几次，留历史会让仓库无限膨胀；jsDelivr 按分支名取最新，不受影响。
- 抓不到的站源会沿用上一轮的文件（`previous_entries`），不会因为 runner 一时连不上就把某个站源从快照里抹掉。
- **花果 / 网果 / 发果在境外 runner 上是 HTTP 403**（Cloudflare / 站点自己的 WAF 按 IP 拦，换 UA 无效），CI 抓不到它们；App 在国内网络下照常现场抓取。
  - 花果、网果已用国内机器跑 `catalogdump` 导出后手工提交到 `catalog` 分支（2151 / 1440 条），之后的 CI 轮次靠 `previous_entries` 一直沿用这份，不会因为抓不到就被抹掉。
  - 发果从国内也拿不到（Cloudflare 直接 403），`index.json` 里没有它。
  - `dumpSource` 有一条硬规矩：**翻页中途出错就算整站失败**，不能把「第 1 页成功、第 2 页 403」的几十条当成完整目录去覆盖上一轮（花果真实目录 2000+，早期就踩过 36 条顶掉全量的坑）。唯一例外是站点把页码夹住（有的站只服务到第 100 页，请求 101 会回 100），那属于正常收尾。

### 红果播放取流（0.8.27）

播放取流是**独立链路**，不在共用的 `hongguoAppRequest` 里：入口 `native/core/provider_hongguo_native_media.go` 的 `resolveHongguoAppMedia`，路由与身份在 `native/core/provider_hongguo_playback_routes.go`。目录 / 详情 / 弹幕继续用原来的共用请求，改播放取流时别顺手改动它。

- 上游的机制是「一个注册身份只能成功取流一次，之后按身份屏蔽」，所以**每一轮都必须注册新身份**，且不写回 `hongguoCatalogState`。换 UA、调签名分支、拉长退避、加间隔都无效 —— 这几条都在 2026-11 的实网对照里逐一排除过。
- 路由顺序：`GET /reading/bookapi/video_tab/multi_video_model/v1/` → 旧 POST 主域 → 旧 POST 备域，每条**单发即换**；全失败才换全新身份重试首选一次。预算常量在 `provider_hongguo_playback_routes.go`（取流 6s / 注册 2.5s / 单发 3s），放宽预算只能治抖动，不要拿它替代「每轮新身份」。
- 成功结果按 `videoID` 缓存在 `hongguoAppClient.mediaCache`（10 分钟 / 64 条），失败绝不缓存。
- 本地验证：`cd native && go build ./... && go vet ./... && gofmt -l . && go test ./core`。要跑真实片源探针，参考 `native/core/provider_hongguo_live_probe_test.go` 的 `HONGGUO_LIVE_PROBE=1` 写法，探针文件用 `zz_` 前缀临时放进 `native/core/`，**跑完必须删除**（默认关闭，绝不能随版本提交）。

## 远程站源地址（加密）

`config/source_mirrors.json` 保存各站源的线路池。App 从 jsDelivr / gh-proxy 多线并行拉取它，改完推 `main` 即可热更新，不必重新发版。0.9.4 起该文件改为 AES-256-GCM 加密文档（`version=2`，外层 `{version, algorithm, data}`，明文为 `{revision, ttlSeconds, sources}`）：

- 密钥 = `sha256("zhenguojianTV/source-mirrors/v2")`，与 `native/core/provider_mirrors.go` 的 `providerMirrorSecret`、`scripts/source_mirrors_crypto.py` 的 `SECRET` 三处必须一致；nonce 12 字节前置（由明文派生，内容不变则密文不变）。**密钥随 APK 分发，加密不是安全边界** —— 它的作用是让只认 `version=1` 明文的旧版客户端无法解析（自动退回内置地址池），必须升级到最新版本才能使用远程站源。
- 维护流程：

  ```sh
  python3 scripts/source_mirrors_crypto.py decrypt --output /tmp/source_mirrors.plain.json
  # 编辑 /tmp/source_mirrors.plain.json 里的 sources
  python3 scripts/source_mirrors_crypto.py encrypt /tmp/source_mirrors.plain.json
  ```

  不指定 `--revision` 时会自动递增，保证新文档在 CDN 旧边缘缓存面前胜出。`scripts/probe_source_health.py` 会解密读取该文件（需要 `pip install cryptography`）。
- 内置地址池仍编译在客户端里：新文档拉不到或解密失败时退回内置池；老版本不再收到远程站源更新。
- 单测在 `scripts/test_source_mirrors_crypto.py` 与 `native/core/provider_mirrors_test.go`（含「旧版明文必须被拒绝」「仓库配置可解密」）。

## 源码结构

| 目录 | 内容 |
| --- | --- |
| `lib/` | 页面、播放器、本地用户、FFI、下载与媒体处理 |
| `native/core/`、`native/bridge/` | Go 站源核心、缓存、下载与 C ABI |
| `native/cmd/` | 辅助工具（`catalogdump` 导出剧集快照） |
| `android/`、`windows/`、`ios/` | 平台工程与必要资源 |
| `scripts/`、`.github/workflows/` | 构建、签名、验证、版本快照与剧集快照 |
| `test/`、`integration_test/` | 自动化与设备回归 |

仓库只提交业务源码，不包含构建产物、依赖缓存、本地机器配置、签名文件与任何密钥。

## 第三方组件

播放器使用 [media_kit](https://github.com/media-kit/media-kit) / libmpv，合并与导出使用 [FFmpegKit min-gpl](https://github.com/sk3llo/ffmpeg_kit_flutter)（含 FFmpeg、x264 / x265 等 GPL 组件，适用上游许可证）。

## 更新日志的写法

`Build APK` 的 release 步骤会从 `CHANGELOG.md` 里抓出**当前版本**的 `### <版本> · <主题>` 小节，生成 Release 说明。只保留各版本最后一版的简短要点（2~4 条），新增版本时在最前面按同样格式追加即可，不需要长篇大论；标题格式不对时 Release 只会有一句兜底文案。
