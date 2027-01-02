<p align="center">
  <img src="./branding/banner.png" width="460" alt="File Browser">
</p>

# File Browser HY

**后端已用 Rust 重构 · Vue 前端**　[简体中文](#简体中文) · [English](#english) · [构建 / Build](#build-from-source) · [下载 / Downloads](#downloads) · [Go 分支 / Legacy Go][legacy]

## 简体中文

File Browser HY 已将原有的 Go 后端用 Rust 重写，保留 Vue 前端。主分支 `main` 提供 Rust 服务端和数据迁移工具。已有 Go 部署请先阅读[迁移与回滚](docs/rust.zh-CN.md)，停服后在备份副本上迁移账号、团队、权限和分享。不要把旧 `filebrowser.db` 直接当作 Rust 状态文件。原 Go 版本保留在 [legacy-go][legacy]。

### 能做什么

| 场景 | 操作与效果 |
| --- | --- |
| 文件管理 | 上传、搜索、预览、编辑、重命名、移动和下载文件。支持断点续传。 |
| 多团队协作 | 一个账号可加入多个团队。例如在设计组编辑文件，在产品组只读。账号原有权限和路径规则继续生效。 |
| 预览与缓存 | 图片、CSV、Office、EPUB 和压缩包预览有资源上限。可按需查看 RAR、7z 和加密 ZIP 中的文件。超过限制时，有下载权限的成员仍可下载原文件。 |
| 账号与审计 | 管理员可强制账号在所有设备下线。按应用日志中的 JSON 字段 `type=audit` 筛选登录、文件、团队和分享事件。 |

### 从当前源码启动

在仓库根目录运行以下命令。Docker Compose 会构建 Rust 和 Vue，使用独立的命名卷，并将端口绑定到本机。Windows 也可以运行 `run.bat`。

```sh
docker compose up -d --build --wait
docker compose logs filebrowser
curl -fsS http://127.0.0.1:8080/health
```

首次启动在日志中查看随机管理员密码，打开 [本机页面](http://127.0.0.1:8080) 用 `admin` 登录并修改密码。保护日志和状态目录。默认卷 `rust_files` 存放文件，`rust_database` 存放 `hy.json` 和配套文件，`rust_config` 存放预览缓存。容器以 UID/GID 1000 运行。使用已有目录前请核对挂载和权限，参见[部署说明](docs/deployment.md)。

### 日常使用

- **上传与浏览**　进入目标目录，点击侧栏“新建文件夹”或工具栏“上传”，也可以把文件拖到列表空白处。默认单击选中、双击打开。按住 Ctrl 或 Cmd 可多选，按住 Shift 可连续选择。
- **预览与整理**　双击文件查看内容。选中文件后用工具栏下载、移动或重命名。可用操作取决于账号和当前团队权限。
- **分享与撤回**　同时拥有分享和下载权限时，单选一个文件或目录，点击“分享”。建议填写有效期和密码后再复制链接，未设置时长的链接不会自动过期。可在“设置 → 分享管理”撤销。
- **切换团队**　在侧栏“切换团队”中选择团队或“个人目录”。先保存编辑并等待上传队列清空。切换会影响同一登录会话下的其他标签页。

### 配置团队

团队隔离默认关闭。下面的路径都相对于文件根目录 `/srv`，启用隔离不会自动移动文件。

1. 管理员先准备独立目录，例如 `/people/lin`、`/teams/design` 和 `/teams/product`。在 **设置 → 用户管理 → 目录范围** 为每个普通账号指定各自的个人目录。个人与团队目录不得是根目录、彼此重叠或包含符号链接。
2. 在 **设置 → 全局设置** 勾选 **启用团队目录隔离** 并保存。在 **团队管理 → 新建团队** 中输入已有的共享目录路径，例如 `/teams/design`。勾选成员后按需设为只读。
3. 用普通账号重新登录，验证团队之间不能互访、只读成员不能写入。管理员需切回个人目录再执行管理操作。

### 公网访问与运维

- 默认仅监听本机回环地址。公网使用时通过 VPN 或带身份验证的 HTTPS 网关访问，启用多因素认证和登录限流。限制源站直连，覆盖页面、API、分享和下载，不要缓存 `/api/`。详见[公网部署检查清单][security]。

- 停服后一起备份状态目录、配置和文件目录。升级和回滚前确认备份可恢复。跨实例续传需要 Linux 上的共享状态目录、文件根目录和 Redis。
- [功能对照](docs/rust-parity.zh-CN.md) · [并发、大文件与断电恢复报告](docs/rust-resilience.zh-CN.md) · [命令行参考](docs/cli/filebrowser.md)

## English

File Browser HY’s backend was rewritten in Rust. It retains the Vue interface for personal and team file management. The original Go implementation lives on [legacy-go][legacy]. Before upgrading, stop the old instance and [convert a backup](docs/installation.md#upgrading-from-go) into a new JSON database. Keep the old state and file snapshots together for rollback.

### Features

- Upload, resume transfers, search, preview, edit, move and download files from a browser.
- Join multiple teams with different permissions in each. An editor in Design can have read-only access in Product. Account permissions and path rules still apply.
- Preview images, CSV, Office files, EPUB and archives within resource limits. Open entries in RAR, 7z and encrypted ZIP archives on demand. Users with download permission can still download the original file when a preview exceeds a limit.
- Sign a user out on all devices. Filter application logs by the JSON field `type=audit` to review sign-ins, file operations, membership changes and shares.

### Run from the checkout

Run `docker compose up -d --build --wait` at the repository root. Check `docker compose logs filebrowser` privately for the initial admin password, sign in at [localhost](http://127.0.0.1:8080) and change it. See [deployment](docs/deployment.md) for storage, reverse proxies and optional Redis.

### Everyday use

- **Upload and browse.** Open the destination folder. Use **New folder** in the sidebar, choose **Upload** in the toolbar, or drop files onto empty space in the list. By default, click to select and double-click to open. Use Ctrl or Cmd to toggle items and Shift to select a range.
- **Preview and organize.** Double-click a file to preview it. Select an item to download, move or rename it. Available actions depend on your account and active team.
- **Share and revoke.** Select a single file or folder and choose **Share**. You need both share and download permissions. Set an expiry and password before copying the link. Without a duration, links never expire. Revoke links under **Settings → Share Management**.
- **Switch teams.** Use **Switch team** in the sidebar to choose a team or **Personal directory**. Save edits and wait for the upload queue to empty. The change affects other tabs in the same session.

### Set up teams

Team isolation is off by default. Enabling it does not move files. All paths below are relative to the file root, which is `/srv` in the container.

1. Create separate directories such as `/people/lin`, `/teams/design` and `/teams/product`. In **Settings → User Management → Scope**, give each non-admin account its own personal directory. Avoid the root itself, overlapping paths and symbolic links.
2. Enable **Settings → Global Settings → Isolate team directories** and save. In **Team management → New team**, enter an existing path such as `/teams/design` under **Shared directory**. Select members, then mark individual members **Read only** as needed.
3. Sign in again with a regular account. Verify that users cannot access unrelated teams or write to read-only folders. Administrators must return to their personal directory to manage settings.

### Network and storage

- Keep the loopback binding. For remote access, use a VPN or an authenticated HTTPS gateway with MFA and login rate limits. Protect the UI, APIs, shares and downloads. Block direct access to the origin and disable caching for `/api/`. See the [deployment checklist in Chinese][security].

## Downloads

<!-- hy-release -->
**[HY Rust v1.0.0-hy](https://github.com/forthedreamhy/filebrowser/releases/tag/v1.0.0-hy)** · `ghcr.io/forthedreamhy/filebrowser:v1.0.0-hy`

- [compose.ghcr.yaml](https://github.com/forthedreamhy/filebrowser/releases/download/v1.0.0-hy/compose.ghcr.yaml)
- [SHA256SUMS](https://github.com/forthedreamhy/filebrowser/releases/download/v1.0.0-hy/SHA256SUMS)
- [filebrowser-v1.0.0-hy-linux-amd64.tar.gz](https://github.com/forthedreamhy/filebrowser/releases/download/v1.0.0-hy/filebrowser-v1.0.0-hy-linux-amd64.tar.gz)
- [filebrowser-v1.0.0-hy-linux-arm64.tar.gz](https://github.com/forthedreamhy/filebrowser/releases/download/v1.0.0-hy/filebrowser-v1.0.0-hy-linux-arm64.tar.gz)
- [filebrowser-v1.0.0-hy-windows-amd64.zip](https://github.com/forthedreamhy/filebrowser/releases/download/v1.0.0-hy/filebrowser-v1.0.0-hy-windows-amd64.zip)
<!-- /hy-release -->

**v1.0.0-hy Docker** · 本版镜像以离线包发布。请先下载 [amd64](https://github.com/forthedreamhy/filebrowser/releases/download/v1.0.0-hy/filebrowser-v1.0.0-hy-docker-amd64.tar) 或 [arm64](https://github.com/forthedreamhy/filebrowser/releases/download/v1.0.0-hy/filebrowser-v1.0.0-hy-docker-arm64.tar) 镜像并校验，再执行下方命令。ARM64 用户请将 `amd64` 替换为 `arm64`。

For v1.0.0-hy, verify and load the offline Docker archive before starting Compose. Replace `amd64` with `arm64` on ARM64.

```sh
docker load -i filebrowser-v1.0.0-hy-docker-amd64.tar
docker compose -f compose.ghcr.yaml up -d --pull never --wait
```


在空目录下载对应平台的压缩包及 `SHA256SUMS`，核对校验和后解压。保留程序旁边的 `frontend/dist/`。Linux 可用 `sha256sum --check --ignore-missing SHA256SUMS`，Windows 可用 `Get-FileHash -Algorithm SHA256`。容器部署请下载同版本的 `compose.ghcr.yaml` 并核对镜像版本，再执行 `docker compose -f compose.ghcr.yaml up -d --wait`。

Verify the selected archive against `SHA256SUMS` before extracting. Keep `frontend/dist/` next to the executable. Linux builds support amd64 and arm64. Windows x64 supports standalone serving. Use Linux or WSL for BoltDB conversion, Unix sockets and shared Redis uploads. For GHCR, use the Compose attachment from the same Rust release.

## Build from source

需要稳定版 Rust、原生编译工具链、Node.js 24 和 pnpm 10.33.4。Windows 可使用 `build.bat`。常规构建无需 Go。以下命令适用于全新安装。

Use stable Rust, a native C toolchain, Node.js 24 and the pnpm version in `frontend/package.json`. For a fresh installation run the following commands from the checkout. The first launch prints the generated admin password.

```sh
pnpm --dir frontend install --frozen-lockfile
pnpm --dir frontend run build
cargo build --release --locked
mkdir -p state data
./target/release/filebrowser-hy -d state/hy.json -r data -a 127.0.0.1 -p 8080
```

[Development and testing](CONTRIBUTING.md) · [CLI](docs/cli/filebrowser.md) · [Installation](docs/installation.md)

## Release workflow

日常推送到 `main` 只运行 CI。正式发布时，先将改动提交并推送到 `main`，再按发布日期创建 `vYY.M.D` 标签。年份取后两位，月、日不补零。例如 2027 年 1 月 2 日为 `v27.1.2`。同一天的标签只能使用一次。无需发布分支。

Push changes to `main` first. Use the release date as the tag, with a two-digit year and unpadded month and day. For example, January 2, 2027 becomes `v27.1.2`. Use each date only once. No release branch is needed.

```bash
git switch main &&
  git pull --ff-only origin main &&
  tag=$(python3 -c 'from datetime import date; d = date.today(); print(f"v{d:%y}.{d.month}.{d.day}")') &&
  git tag -a -m "File Browser HY $tag" -- "$tag" &&
  git push origin "refs/tags/$tag"
```

- 支持轻量标签和带注释标签。标签决定发布程序的版本号、镜像名、压缩包名和 Compose 附件中的镜像版本。
- 默认自动生成中英文更新说明。工作流从当前标签的历史中选择版本号低于本版的最高正式 HY Release，按类别列出此后到当前标签的非合并提交，附提交链接和版本对比链接。草稿、预发布和只有标签的版本不参与选择。
- 提交标题用中文或英文即可。Actions 在只读任务中下载并校验翻译模型，在运行器内翻译标题，无需 API 密钥。机器翻译可能误解技术术语。需要校对或补充升级步骤时，可在打标签前提交双语 `docs/releases/<标签>.md`，该文件会完整替代自动说明。
- CI 和双架构容器验证全部通过后，工作流发布镜像及带校验和的 GitHub Release。已有版本不会被覆盖。失败后先检查同名草稿及镜像，再从 Actions 重试，不要强制移动标签。
- `ghcr.io/forthedreamhy/filebrowser:latest` 仅随更高的正式 HY 版本更新。普通提交、草稿、预发布和旧版重跑不会令它回退。需要可重复部署时请固定版本号或镜像摘要。
- 确认 `latest` 与最高正式版一致后，Actions 会把 `main` 的 `compose.ghcr.yaml` 和README 下载链接同步到该版本。同步提交不计入下次更新说明。若同步失败，可在 Actions 中从 `main` 重跑 **Update HY latest**，无需重新打标签。继续开发前请先拉取 `main`。

Both lightweight and annotated tags are supported. The tag sets the binary version, image tag, archive names and Compose image.

Release notes are generated in Chinese and English. The baseline is the highest lower stable HY release in the tagged commit’s history. Drafts, prereleases and tags without releases are excluded. The notes group non-merge commits by category and link to each commit and the full comparison.

Write commit titles in either language. A read-only job downloads and verifies the translation model, then translates titles on the runner without an API key. Machine translation can misinterpret technical terms. To supply reviewed notes or upgrade instructions, commit a bilingual `docs/releases/<tag>.md` before tagging. This file replaces the generated notes.

CI and native amd64 and arm64 container checks must pass before the workflow publishes the image and GitHub Release with checksums. Check for an existing draft or image before retrying a failed run. Do not move published tags. The public `latest` image advances only to a higher stable HY release. Pin a version or digest for reproducible deployments.

Once `latest` matches the highest stable HY release, Actions updates `compose.ghcr.yaml` and the README download links on `main`. The next release notes omit this automated commit. If the sync fails, run **Update HY latest** on `main` again without creating another tag. Pull `main` before continuing development.

## License

本项目独立维护自 [File Browser][upstream] 派生的 HY 版本。上游已停止维护。请关注[上游安全公告][advisories]。

File Browser HY is an independently maintained fork of [File Browser][upstream]. Upstream maintenance has ended. Review the [upstream security advisories][advisories].

[Apache License 2.0][license] © File Browser Contributors

[legacy]: https://github.com/forthedreamhy/filebrowser/tree/legacy-go
[security]: docs/public-access.zh-CN.md
[license]: LICENSE
[upstream]: https://github.com/filebrowser/filebrowser
[advisories]: https://github.com/filebrowser/filebrowser/security/advisories
