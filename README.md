<p align="center">
  <img src="./branding/banner.png" width="460" alt="File Browser">
</p>

# File Browser HY

**[Rust 后端 0.6.0 · 构建、迁移与回滚](docs/rust.zh-CN.md)**　保留 Vue 界面，可从 Go 版 BoltDB 备份导入账号、团队、权限及分享。详见[功能对照](docs/rust-parity.zh-CN.md)和[持续压测、大文件与断电恢复报告](docs/rust-resilience.zh-CN.md)。下方原版发布包和容器仍使用 Go 后端。

**[简体中文](#简体中文) · [English](#english)**　|　[Latest release][latest] · [Docker / GHCR][image] · [Downloads](#downloads) · [Build from source](#build-from-source)

面向多团队的自托管文件管理器。在浏览器中管理服务器上的文件，为每个成员分配个人目录和多个团队共享目录。

A self-hosted file manager for teams. Browse files on your server, give each member a personal folder, and share directories across teams.

## 简体中文

以下示例固定使用 **HY v3.0.4-hy**，最新版本见[发布页][latest]。安装请使用[正式版附件][release]或[对应标签的源码][source]。日常开发使用默认分支 `main`，其代码可能领先于正式版。仓库里的 `compose.yaml` 指向上游镜像，部署 HY 请使用 `compose.ghcr.yaml`。

### 能做什么

| 场景 | 操作与效果 |
| --- | --- |
| 文件管理 | 上传、搜索、预览、编辑、重命名、移动和下载文件。支持断点续传。 |
| 多团队协作 | 一个账号可加入多个团队。例如在设计组编辑文件，在产品组只读。账号原有权限和路径规则继续生效。 |
| 预览与缓存 | 图片、CSV、Office、EPUB 和压缩包预览有资源上限。可按需查看 RAR、7z 和加密 ZIP 中的文件。超过限制时，有下载权限的成员仍可下载原文件。 |
| 账号与审计 | 管理员可强制账号在所有设备下线。按应用日志中的 JSON 字段 `type=audit` 筛选登录、文件、团队和分享事件。 |

### 用 Docker Compose 安装

适用于全新安装，需要 Linux、Docker Engine 和 Compose v2。已有实例请先看[升级与回滚](#升级与回滚)。公开镜像支持 Linux amd64 和 arm64，无需登录 GHCR。

**1. 下载并校验。** 在新的部署目录中获取该版本的配置，确认输出 `compose.ghcr.yaml: OK`。

```bash
release=https://github.com/forthedreamhy/filebrowser/releases/download/v3.0.4-hy
mkdir filebrowser-hy && cd filebrowser-hy &&
  curl -fLO "$release/compose.ghcr.yaml" &&
  curl -fLO "$release/SHA256SUMS" &&
  sha256sum --check --ignore-missing SHA256SUMS
```

**2. 确认数据位置。** 新安装默认使用下列命名卷。固定部署目录与 Compose 项目名，避免重启时意外创建空卷。

| 命名卷 | 容器路径 | 用途 |
| --- | --- | --- |
| `files` | `/srv` | 用户文件。使用已有目录时，启动前将 `files:/srv` 改为实际挂载，例如 `/data/team-files:/srv`，核对 UID/GID `1000:1000` 的读写权限。 |
| `config` | `/config` | 配置文件 `settings.json`。预览缓存位于 `previews/`，可重新生成。 |
| `database` | `/database` | 账号、权限、会话和分享信息保存在 `filebrowser.db`。停服后备份。 |

**3. 启动并验证。** 以下命令均在部署目录中执行。

```bash
docker compose -f compose.ghcr.yaml pull
docker compose -f compose.ghcr.yaml up -d --wait
docker compose -f compose.ghcr.yaml ps
curl -fsS http://127.0.0.1:8080/health
```

健康接口应返回 `{"status":"OK"}`。在部署主机打开 [http://127.0.0.1:8080](http://127.0.0.1:8080/)。服务器在远端时可先通过 SSH 本地端口转发访问。

**4. 首次登录。** 新数据库初始化时会为 `admin` 生成随机密码。只在受信任的终端执行 `docker compose -f compose.ghcr.yaml logs filebrowser` 查看首次启动日志。登录后点击侧栏用户名，进入 **个人设置 → 更改密码**，保存并重新登录。请勿转发原始日志。已有数据库沿用原账号。

其他方式可选 [Docker 单容器](#docker-run)、[Linux 或 Windows 程序包](#downloads)和[源码构建](#build-from-source)。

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
- Compose 将 `FB_CACHE_DIR` 设为 `/config/previews`。默认每实例上限为 1024 MiB，保留 720 小时，启动时及之后每小时清理。可用 `FB_CACHE_MAX_SIZE_MB` 和 `FB_CACHE_MAX_AGE` 调整。原文件不计入缓存。
- 当前主线按容器内存限额、图片尺寸和色深调节图片缩放并发。`FB_IMAGE_PROCESSORS` 仍是上限（默认 4）。若未配置 `GOMEMLIMIT`，服务会在缩放时将 Go 进程的软内存目标设为检测到的容器限额的 2/3。详见[预览资源限制](docs/public-access.zh-CN.md#预览资源与磁盘缓存)。
- 多实例断点续传需要同一份文件、有效的跨节点文件锁和共享的 Redis 上传长度缓存。上线前在目标存储验证并发写入。用过旧版 Redis 示例固定凭据的部署应轮换凭据。

### 升级与回滚

1. 暂停写入，记录镜像摘要、端口、项目名和实际挂载。用原部署方式停服，同步备份数据库、配置和用户文件。不要执行 `docker compose down -v`，它会删除命名卷。
2. 校验新版附件，保留原挂载和自定义配置，再执行上面的拉取、启动和健康检查命令。验证原账号、文件、权限与预览后恢复写入。从上游迁入时需重新登录。若意外出现数据库初始化提示，立即停服检查挂载。
3. 回滚时先保留升级后新增的数据，再恢复旧镜像、部署文件和同一时间点的备份。重新开放访问前复核恢复出来的会话和分享。

## English

These examples pin **HY v3.0.4-hy**. See the [latest release][latest] for newer builds. Use the [release assets][release] or the [tagged source][source]. Development takes place on `main`, which may be ahead of the latest release. Use `compose.ghcr.yaml` for HY. The repository's `compose.yaml` points to the upstream image.

### Features

- Upload, resume transfers, search, preview, edit, move and download files from a browser.
- Join multiple teams with different permissions in each. An editor in Design can have read-only access in Product. Account permissions and path rules still apply.
- Preview images, CSV, Office files, EPUB and archives within resource limits. Open entries in RAR, 7z and encrypted ZIP archives on demand. Users with download permission can still download the original file when a preview exceeds a limit.
- Sign a user out on all devices. Filter application logs by the JSON field `type=audit` to review sign-ins, file operations, membership changes and shares.

### Install with Docker Compose

For a fresh install on Linux, use Docker Engine and Compose v2. For an existing installation, read [Upgrade and rollback](#upgrade-and-rollback) first. The public image supports Linux amd64 and arm64. You can pull it without signing in.

**1. Download and verify.** Start in a new directory. Check for `compose.ghcr.yaml: OK` before continuing.

```bash
release=https://github.com/forthedreamhy/filebrowser/releases/download/v3.0.4-hy
mkdir filebrowser-hy && cd filebrowser-hy &&
  curl -fLO "$release/compose.ghcr.yaml" &&
  curl -fLO "$release/SHA256SUMS" &&
  sha256sum --check --ignore-missing SHA256SUMS
```

**2. Check the volumes.** Keep the same deployment directory and Compose project name so subsequent starts reuse the same data.

| Volume | Container path | Contents |
| --- | --- | --- |
| `files` | `/srv` | User files. For an existing directory, replace `files:/srv` with a bind mount such as `/data/team-files:/srv` before starting. Check access for UID/GID `1000:1000`. |
| `config` | `/config` | Back up `settings.json`. The preview cache under `previews/` can be regenerated. |
| `database` | `/database` | Accounts, permissions, sessions and shares in `filebrowser.db`. Stop the service before backing it up. |

**3. Start and verify.** Run these commands in the deployment directory.

```bash
docker compose -f compose.ghcr.yaml pull
docker compose -f compose.ghcr.yaml up -d --wait
docker compose -f compose.ghcr.yaml ps
curl -fsS http://127.0.0.1:8080/health
```

The health check should return `{"status":"OK"}`. Open [http://127.0.0.1:8080](http://127.0.0.1:8080/) on the host. For a remote server, use SSH local port forwarding for setup.

**4. Sign in.** A new database generates a random password for `admin`. Run `docker compose -f compose.ghcr.yaml logs filebrowser` in a trusted terminal to see the first startup messages. Click your username in the sidebar, open **Profile Settings → Change Password**, save and sign in again. Keep startup logs private. Existing databases retain their accounts.

Other options include [Docker without Compose](#docker-run), [Linux and Windows binaries](#downloads) and [building from source](#build-from-source).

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
- Compose sets `FB_CACHE_DIR=/config/previews`. The default per-instance preview cache is 1024 MiB with a maximum age of 720 hours. Cleanup runs at startup and hourly. Adjust `FB_CACHE_MAX_SIZE_MB` and `FB_CACHE_MAX_AGE` as needed. Original files do not count toward the cache limit.
- On `main`, image resizing adapts to the container memory limit, image dimensions and bit depth. `FB_IMAGE_PROCESSORS` remains the upper bound (default 4). Unless you set `GOMEMLIMIT`, resizing also adjusts the Go process's soft memory target to two thirds of the detected container limit.
- Resumable uploads across instances require the same files, working cross-host locks and a shared Redis upload-length cache. Test concurrent writes on the target storage. Rotate credentials if your deployment used the old Redis example values.

### Upgrade and rollback

1. Pause writes. Record the image digest, ports, project name and mounts. Stop the service and back up the database, configuration and files together. Avoid `docker compose down -v` because it removes named volumes.
2. Verify the new assets and preserve the original mounts and custom settings. Pull, start and check health as above. Confirm accounts, files, permissions and previews before reopening writes. Users migrating from upstream must sign in again. If setup unexpectedly creates a new database, stop and check the mounts.
3. To roll back, save any new data first. Restore the previous image, deployment files and matching backup. Review restored sessions and shares before reopening access.

## Docker run

不使用 Compose 时，可用下面的命令独立启动。它使用另一组命名卷，与 Compose 二选一。首次启动在受信任的终端执行 `docker logs filebrowser-hy` 查看初始化信息。

Use this standalone setup as an alternative to Compose. It creates a separate set of named volumes. On first startup, view the initialization messages with `docker logs filebrowser-hy` in a trusted terminal.

```bash
docker pull ghcr.io/forthedreamhy/filebrowser:v3.0.4-hy
docker run -d --name filebrowser-hy --restart unless-stopped \
  -p 127.0.0.1:8080:80 \
  -v fb-files:/srv -v fb-config:/config -v fb-database:/database \
  -e FB_CACHE_DIR=/config/previews \
  ghcr.io/forthedreamhy/filebrowser:v3.0.4-hy
```

## Downloads

| 系统 / Platform | 下载 / Download |
| --- | --- |
| Linux amd64 | [filebrowser-v3.0.4-hy-linux-amd64.tar.gz][linux64] |
| Linux arm64 | [filebrowser-v3.0.4-hy-linux-arm64.tar.gz][linuxarm] |
| Windows amd64 | [filebrowser-v3.0.4-hy-windows-amd64.zip][win64] |
| Docker Compose | [compose.ghcr.yaml][compose] |
| SHA-256 | [SHA256SUMS][sums] |

下载对应压缩包和校验文件。校验通过后解压，在解压目录用普通用户运行。首次启动在终端查看管理员初始信息。二进制默认关闭磁盘预览缓存。

Download the archive and checksum file. Verify the archive, extract it and run the program as an unprivileged user from the extracted directory. The first startup prints the initial admin details in the terminal. Disk preview caching is off by default for standalone binaries.

**Linux**

```bash
sha256sum --check --ignore-missing SHA256SUMS
```

解压所选架构的包后运行。Run after extracting the archive for your architecture.

```bash
mkdir -p files state
./filebrowser --address 127.0.0.1 --port 8080 --root ./files --database ./state/filebrowser.db
```

**Windows · PowerShell 7**

```powershell
$archive = 'filebrowser-v3.0.4-hy-windows-amd64.zip'
$hash = (Get-FileHash -Algorithm SHA256 -LiteralPath $archive).Hash
if ("$hash  $archive" -notin (Get-Content -LiteralPath SHA256SUMS)) { throw 'SHA-256 mismatch' }
Expand-Archive -LiteralPath $archive -DestinationPath ./filebrowser-hy
Set-Location ./filebrowser-hy
New-Item -ItemType Directory -Path files,state -Force | Out-Null
./filebrowser.exe --address 127.0.0.1 --port 8080 --root ./files --database ./state/filebrowser.db
```

## Build from source

使用 Go 1.26、Node.js 24 和 pnpm 10.33.4。先构建前端，Go 再嵌入静态资源。以下命令检出正式版标签，日常开发请使用 `main`。pnpm 11 会忽略此版本的归档预览补丁。

Use Go 1.26, Node.js 24 and pnpm 10.33.4. Build the frontend first so Go can embed its assets. These commands check out the release tag. For development, use `main`. pnpm 11 ignores the archive preview patch in this release.

```bash
git clone --no-checkout https://github.com/forthedreamhy/filebrowser.git
cd filebrowser
git switch --detach refs/tags/v3.0.4-hy
npx --yes pnpm@10.33.4 --dir frontend install --frozen-lockfile
npx --yes pnpm@10.33.4 --dir frontend run test
npx --yes pnpm@10.33.4 --dir frontend run build
go test ./...
go build -o filebrowser .
```

[命令行参数 / CLI reference][cli] · [发布流程 / Release workflow][workflow] · [预览组件声明 / Archive decoder notices][notices]

## Release workflow

日常推送到 `main` 只运行 CI。正式发布时，先将改动提交并推送到 `main`，再输入尚未使用的 `vX.Y.Z-hy` 标签。无需发布分支。

Push changes to `main` first. Enter an unused `vX.Y.Z-hy` tag to publish from `main`. No release branch is needed.

```bash
git switch main &&
  git pull --ff-only origin main &&
  read -rp '新标签 / New tag (vX.Y.Z-hy) > ' tag &&
  git tag -a -m "File Browser HY $tag" -- "$tag" &&
  git push origin "refs/tags/$tag"
```

- 支持轻量标签和带注释标签。标签决定发布程序的版本号、镜像名、压缩包名和 Compose 附件中的镜像版本。
- 默认自动生成中英文更新说明。工作流从当前标签的历史中选择版本号低于本版的最高正式 HY Release，按类别列出此后到当前标签的非合并提交，附提交链接和版本对比链接。草稿、预发布和只有标签的版本不参与选择。
- 提交标题用中文或英文即可。Actions 在只读任务中下载并校验翻译模型，在运行器内翻译标题，无需 API 密钥。机器翻译可能误解技术术语。需要校对或补充升级步骤时，可在打标签前提交双语 `docs/releases/<标签>.md`，该文件会完整替代自动说明。
- CI 和双架构容器验证全部通过后，工作流发布镜像及带校验和的 GitHub Release。已有版本不会被覆盖。失败后先检查同名草稿及镜像，再从 Actions 重试，不要强制移动标签。
- `ghcr.io/forthedreamhy/filebrowser:latest` 仅随更高的正式 HY 版本更新。普通提交、草稿、预发布和旧版重跑不会令它回退。需要可重复部署时请固定版本号或镜像摘要。
- 确认 `latest` 与最高正式版一致后，Actions 会把 `main` 的 `compose.ghcr.yaml` 和中英文 README 安装示例、下载链接同步到该版本。同步提交不计入下次更新说明。若同步失败，可在 Actions 中从 `main` 重跑 **Update HY latest**，无需重新打标签。继续开发前请先拉取 `main`。

Both lightweight and annotated tags are supported. The tag sets the binary version, image tag, archive names and Compose image.

Release notes are generated in Chinese and English. The baseline is the highest lower stable HY release in the tagged commit’s history. Drafts, prereleases and tags without releases are excluded. The notes group non-merge commits by category and link to each commit and the full comparison.

Write commit titles in either language. A read-only job downloads and verifies the translation model, then translates titles on the runner without an API key. Machine translation can misinterpret technical terms. To supply reviewed notes or upgrade instructions, commit a bilingual `docs/releases/<tag>.md` before tagging. This file replaces the generated notes.

CI and native amd64 and arm64 container checks must pass before the workflow publishes the image and GitHub Release with checksums. Check for an existing draft or image before retrying a failed run. Do not move published tags. The public `latest` image advances only to a higher stable HY release. Pin a version or digest for reproducible deployments.

Once `latest` matches the highest stable HY release, Actions updates `compose.ghcr.yaml` and the bilingual README examples and download links on `main`. The next release notes omit this automated commit. If the sync fails, run **Update HY latest** on `main` again without creating another tag. Pull `main` before continuing development.

## License

本项目独立维护自 [File Browser][upstream] 派生的 HY 版本。上游已停止维护。请关注[上游安全公告][advisories]。

File Browser HY is an independently maintained fork of [File Browser][upstream]. Upstream maintenance has ended. Review the [upstream security advisories][advisories].

[Apache License 2.0][license] © File Browser Contributors

[latest]: https://github.com/forthedreamhy/filebrowser/releases/latest
[release]: https://github.com/forthedreamhy/filebrowser/releases/tag/v3.0.4-hy
[image]: https://github.com/forthedreamhy/filebrowser/pkgs/container/filebrowser
[source]: https://github.com/forthedreamhy/filebrowser/tree/refs/tags/v3.0.4-hy
[security]: https://github.com/forthedreamhy/filebrowser/blob/refs/tags/v3.0.4-hy/docs/public-access.zh-CN.md
[cli]: https://github.com/forthedreamhy/filebrowser/blob/refs/tags/v3.0.4-hy/docs/cli/filebrowser.md
[workflow]: https://github.com/forthedreamhy/filebrowser/blob/main/.github/workflows/release-hy.yml
[notices]: https://github.com/forthedreamhy/filebrowser/blob/refs/tags/v3.0.4-hy/frontend/public/vendor/archive-NOTICES.txt
[license]: https://github.com/forthedreamhy/filebrowser/blob/refs/tags/v3.0.4-hy/LICENSE
[linux64]: https://github.com/forthedreamhy/filebrowser/releases/download/v3.0.4-hy/filebrowser-v3.0.4-hy-linux-amd64.tar.gz
[linuxarm]: https://github.com/forthedreamhy/filebrowser/releases/download/v3.0.4-hy/filebrowser-v3.0.4-hy-linux-arm64.tar.gz
[win64]: https://github.com/forthedreamhy/filebrowser/releases/download/v3.0.4-hy/filebrowser-v3.0.4-hy-windows-amd64.zip
[compose]: https://github.com/forthedreamhy/filebrowser/releases/download/v3.0.4-hy/compose.ghcr.yaml
[sums]: https://github.com/forthedreamhy/filebrowser/releases/download/v3.0.4-hy/SHA256SUMS
[upstream]: https://github.com/filebrowser/filebrowser
[advisories]: https://github.com/filebrowser/filebrowser/security/advisories
