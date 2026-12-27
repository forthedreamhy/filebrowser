<p align="center">
  <img src="./branding/banner.png" width="480" alt="File Browser">
</p>

# File Browser HY · v3.0.0-hy

面向多团队协作的自托管文件管理器。把服务器上的目录交给 File Browser，成员就能在浏览器里上传、搜索、预览、编辑和分享文件。这个分支沿用原有文件操作方式，增加了团队目录、服务端会话撤销和操作审计。

[下载 v3.0.0-hy](https://github.com/forthedreamhy/filebrowser/releases/tag/v3.0.0-hy) · [对应源码](https://github.com/forthedreamhy/filebrowser/tree/refs/tags/v3.0.0-hy) · [多团队部署与验收指南](https://github.com/forthedreamhy/filebrowser/blob/refs/tags/v3.0.0-hy/docs/public-access.zh-CN.md) · [命令行参数](https://github.com/forthedreamhy/filebrowser/blob/refs/tags/v3.0.0-hy/docs/cli/filebrowser.md)

> [!IMPORTANT]
> 本页介绍 `forthedreamhy/filebrowser` 的 **v3.0.0-hy**。默认分支 `master` 的代码可能与发布版不同。部署请使用 Release 附件 **`compose.ghcr.yaml`**，仓库原有的 `compose.yaml` 指向上游镜像。

## 这个版本有哪些变化

| 功能 | 对成员和管理员的影响 |
| --- | --- |
| 一人多团队 | 从侧栏切换个人目录和团队共享目录。每个团队可以独立设置只读成员，原有账号权限和路径规则继续生效。 |
| 会话撤销 | 在线退出会撤销当前登录。管理员可以强制账号在所有设备下线，修改密码、目录或访问权限时也会撤销受影响账号的会话。 |
| 操作审计 | 应用日志中可按 JSON 字段 `type=audit` 筛选登录、团队变更、文件操作和分享事件，核对操作人、团队、时间和结果。 |
| 文件预览 | 对图片、CSV、Office、EPUB 和压缩包等设置处理上限。支持按需查看归档内的文件。超限时，有下载权限的成员仍可下载原文件。 |
| 缓存清理 | 缩略图和缩放预览按容量和生成时间自动清理，原始文件不计入缓存额度。 |

## 用 Docker Compose 部署

以下步骤适用于全新安装，使用 Docker Engine、Compose v2 和 Linux 终端。已有实例请先看[升级与回滚](#升级与回滚)。

### 1. 下载并校验

[GHCR 镜像](https://github.com/forthedreamhy/filebrowser/pkgs/container/filebrowser) 已公开，支持 Linux amd64 和 arm64，无需登录即可拉取。只需镜像时可直接执行以下命令。

```bash
docker pull ghcr.io/forthedreamhy/filebrowser:v3.0.0-hy
```

使用 Compose 时，在一个新的部署目录中下载 [compose.ghcr.yaml](https://github.com/forthedreamhy/filebrowser/releases/download/v3.0.0-hy/compose.ghcr.yaml) 和 [SHA256SUMS](https://github.com/forthedreamhy/filebrowser/releases/download/v3.0.0-hy/SHA256SUMS)。确认校验通过后再继续。

```bash
release=https://github.com/forthedreamhy/filebrowser/releases/download/v3.0.0-hy
curl -fLO "$release/compose.ghcr.yaml"
curl -fLO "$release/SHA256SUMS"
sha256sum --check --ignore-missing SHA256SUMS
```

### 2. 确认数据位置

发布版 Compose 使用三个命名卷。固定部署目录和 Compose 项目名，避免下次启动时误用新卷。

| 卷 | 容器路径 | 内容与建议 |
| --- | --- | --- |
| `files` | `/srv` | 个人与团队文件。新卷初始为空。要使用已有文件，先将 `files:/srv` 改为实际挂载，例如 `/data/team-files:/srv`，并核对容器用户 `1000:1000` 的访问权限。 |
| `config` | `/config` | 备份配置文件 `settings.json`。预览缓存 `previews/` 可重新生成。 |
| `database` | `/database` | Bolt 数据库 `filebrowser.db` 保存账号、权限、会话和分享等。停服后备份，限制读取权限。 |

Compose 设置了 `FB_CACHE_DIR=/config/previews`。默认每实例缓存上限为 **1024 MiB**，保留 **720 小时**，启动时和之后每小时清理，达到容量上限时优先回收旧缓存。可在服务的 `environment` 中调整 `FB_CACHE_MAX_SIZE_MB` 和 `FB_CACHE_MAX_AGE`。直接运行二进制时，磁盘缓存默认关闭。

### 3. 启动并验证

```bash
docker compose -f compose.ghcr.yaml pull
docker compose -f compose.ghcr.yaml up -d --wait
docker compose -f compose.ghcr.yaml ps
docker compose -f compose.ghcr.yaml exec -T filebrowser filebrowser version
curl -fsS http://127.0.0.1:8080/health
```

健康检查应返回 `{"status":"OK"}`。在部署主机打开 [http://127.0.0.1:8080](http://127.0.0.1:8080/)。远程部署可先通过 SSH 本地端口转发访问，保持应用端口只绑定回环地址。

首次创建数据库时，服务会生成 `admin` 的随机密码。仅在受信任的管理员终端用 `docker compose -f compose.ghcr.yaml logs filebrowser` 查看首次启动日志，登录后立即修改密码。限制日志访问，不要转发原始日志或截图。已有数据库沿用原账号。

## 配置团队与公网访问

团队隔离默认关闭，升级不会移动原有文件。以设计组和产品组为例，管理员可按以下步骤配置。

1. 在文件根目录下准备 `/people/lin`、`/teams/design` 和 `/teams/product`。在“用户管理”中为每个普通账号指定独立个人目录。个人与团队目录不能使用根目录、相互嵌套或包含符号链接。
2. 在“设置 → 全局设置”勾选“启用团队目录隔离”并保存，再到“设置 → 团队管理”分别选择两个已有共享目录并添加成员。同一人可以在设计组编辑、在产品组只读。
3. 让成员重新登录，通过侧栏切换团队。切换会影响同一登录的其他标签页，请先保存编辑并等待上传完成。用普通测试账号验证列表、搜索、预览、下载和分享，再确认只读成员不能写入。

> [!WARNING]
> 上游已停止提供安全更新。**不要将应用端口直接暴露到公网。** 使用 VPN 或具备身份验证的 HTTPS 网关，限制成员范围，开启多因素认证和登录限流。确保页面、API、上传、下载和分享都经过网关，检查 IPv4 和 IPv6 均无法绕过网关直连。

- 保持命令执行、操作钩子、免登录、自助注册和跟随外部符号链接关闭。只挂载需要共享的文件，数据库、配置和备份应放在文件根目录之外。
- 网关不要缓存 `/api/` 响应。限制审计日志访问并配置轮转。成员离职时，同时撤销外部身份、应用会话、团队成员资格和已有分享。强制下线后，仍有效的外部身份可以再次登录。
- [多团队部署与验收指南](https://github.com/forthedreamhy/filebrowser/blob/refs/tags/v3.0.0-hy/docs/public-access.zh-CN.md) 列出了代理配置、会话失效范围、预览限额和上线检查项。

## 升级与回滚

1. **停写并备份。** 记录当前镜像摘要、部署文件、项目名和实际挂载。用原部署方式停服，备份数据库、配置和用户文件，确认可以恢复。使用本页 Compose 时执行 `docker compose -f compose.ghcr.yaml stop`。不要使用 `down -v`，它会删除命名卷。
2. **核对挂载再升级。** 校验新版本附件，保留原端口、卷和自定义配置。旧部署若使用其他卷名或宿主机目录，请显式对应到上表路径。执行新版本的 `pull` 和 `up -d --wait`，验证健康检查、原账号、文件、团队权限与预览后再恢复写入。从上游迁入时所有人需重新登录。若意外出现初始化提示，立即停服核对数据库挂载。
3. **回滚时恢复一致的备份。** 停止新版本，保留升级后新增的数据，再恢复旧镜像、旧部署文件及同一时间点的数据库、配置和文件。恢复旧库可能恢复当时的会话与分享，重新开放访问前请复核并撤销已失效的授权。

## 二进制与源码构建

也可从同一 Release 下载 [Linux amd64](https://github.com/forthedreamhy/filebrowser/releases/download/v3.0.0-hy/filebrowser-v3.0.0-hy-linux-amd64.tar.gz)、[Linux arm64](https://github.com/forthedreamhy/filebrowser/releases/download/v3.0.0-hy/filebrowser-v3.0.0-hy-linux-arm64.tar.gz) 或 [Windows amd64](https://github.com/forthedreamhy/filebrowser/releases/download/v3.0.0-hy/filebrowser-v3.0.0-hy-windows-amd64.zip)。用 `SHA256SUMS` 核对后解压。使用非特权账号运行，显式指定文件根目录和独立数据库路径。例如在 Linux 的空工作目录中运行以下命令。

```bash
mkdir -p files state
./filebrowser --address 127.0.0.1 --port 8080 --root ./files --database ./state/filebrowser.db
```

源码构建使用 Go 1.26、Node.js 24 和 pnpm 10.33.4。pnpm 11 会忽略本版本在 `package.json` 中声明的归档预览补丁，导致锁文件校验失败。以下命令通过 `npx` 固定 pnpm 版本，先构建前端，再由 Go 嵌入页面和预览资源。

```bash
git clone --no-checkout https://github.com/forthedreamhy/filebrowser.git
cd filebrowser
git switch --detach refs/tags/v3.0.0-hy
npx --yes pnpm@10.33.4 --dir frontend install --frozen-lockfile
npx --yes pnpm@10.33.4 --dir frontend run test
npx --yes pnpm@10.33.4 --dir frontend run build
go test ./...
go build -o filebrowser .
```

## 维护者发布

本仓库的 [HY 发布流程](https://github.com/forthedreamhy/filebrowser/blob/refs/tags/v3.0.0-hy/.github/workflows/release-hy.yml) 由推送 `release/vX.Y.Z-hy` 分支触发。推送前确认已启用 Actions，并同步更新 `version/version.go`、`compose.ghcr.yaml`、README 和 `docs/releases/vX.Y.Z-hy.md`。已存在的版本标签会阻止发布。

两个 Linux 架构分别构建并验证容器。全部通过后，工作流用 GitHub 自动提供的 `GITHUB_TOKEN` 发布 GHCR 版本镜像和 GitHub Release，无需 Docker Hub 凭据。流程不会更新 `latest`、修改包的可见性或部署到服务器。

## 上游与许可

本项目由 [File Browser](https://github.com/filebrowser/filebrowser) 派生，独立维护 HY 版本。上游于 2026 年 9 月 1 日归档，历史风险见[上游安全公告](https://github.com/filebrowser/filebrowser/security/advisories)和[命令执行说明](https://github.com/filebrowser/filebrowser/issues/5199)。

[Apache License 2.0](https://github.com/forthedreamhy/filebrowser/blob/refs/tags/v3.0.0-hy/LICENSE) © File Browser Contributors · [归档解码器第三方声明](https://github.com/forthedreamhy/filebrowser/blob/refs/tags/v3.0.0-hy/frontend/public/vendor/archive-NOTICES.txt)
