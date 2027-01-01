# File Browser HY · Rust 迁移与验收

`main` 的 Rust 后端和迁移工具共用一个可执行文件，界面沿用 Vue。原 Go 实现保留在 [legacy-go](https://github.com/forthedreamhy/filebrowser/tree/legacy-go)。正式安装包无需安装编译器、Go 或 Node.js。

## 验证安装包

从同一个 Rust Release 下载适用架构的压缩包和 `SHA256SUMS` 到空目录。在 Linux 上校验并解压，保留程序旁的 `frontend/dist/`。以下示例从解压目录运行。本地打包文件在 `dist/hy/`。

```sh
sha256sum -c --ignore-missing SHA256SUMS
tar -xzf filebrowser-*-linux-*.tar.gz
./filebrowser-hy version
./filebrowser-hy serve --help
```

Windows x64 用户在 PowerShell 中用 `Get-FileHash -Algorithm SHA256` 对照校验和，解压 ZIP 后使用 `.\filebrowser-hy.exe`。Windows 原生版支持单实例服务。旧库转换、Unix Socket、Unix 权限设置和 Redis 多实例上传请使用 Linux 或 WSL。Windows 迁移时在 WSL 中用 Linux 程序完成下方转换，停服后把新状态目录复制到 Windows，启动时用 `-r` 指定本地文件副本，并重新核对路径、大小写与目录权限。Windows 不执行 Unix 目录同步，断电测试结论限于报告中的 Linux 环境。

## 在副本上迁移 Go 版

1. 停止旧实例并备份同一时点的 `filebrowser.db`、配置和文件目录。演练时使用可信的停服备份和可写的文件副本。下文的 `/backup/filebrowser.db`、`/staging/files` 为示例路径。请用独立的服务账号和目录，确认没有继承生产环境的 `FB_*` 变量。
2. 运行迁移。工具只读打开本仓库 Go 版的 Storm/BoltDB 版本 2，不移动用户文件，不覆盖已有目标库。此步骤无需 `init`，也无需提供密码。

```sh
umask 077
mkdir -p state
./filebrowser-hy -d state/hy.json migrate /backup/filebrowser.db
./filebrowser-hy -d state/hy.json config cat
./filebrowser-hy -d state/hy.json users ls
```

3. 核对账号、团队、分享总数和认证方式。迁移保留用户 ID、bcrypt 密码哈希、偏好、权限、路径规则、团队成员与只读标记、分享标识、目录、密码哈希、下载令牌和有效期。0.4 起，新迁移会读取 Storm 的账号和团队自增计数，避免复用备份前已删除的 ID。先前版本生成的 Rust 库无法从现存记录还原这段历史。过期分享计入总数，公开访问会失败。旧会话和未完成的上传不会迁移。无法解析的规则、重复或重叠的隔离目录、缺少管理员等情况会中止写入。
4. **升级提醒**　从 0.3 起，程序会读取库中保存的 `server.enableExec` 和 `server.followExternalSymlinks`，包括从 Go 迁移和早期 Rust 试用版保留下来的值。首次演练建议显式关闭这两项。检查导入的 `server`、认证程序和品牌资源路径。若原配置包含 Unix Socket、TLS、外部认证程序或自定义目录，请先在副本中改成演练环境的设置。下方命令适合本地账号和普通 HTTP。需要清空导入的 Socket 或证书路径时，可在停服状态执行 `./filebrowser-hy -d state/hy.json config set --socket= --cert= --key=`。服务启动后，所有文件操作都会作用于指定的根目录。

```sh
./filebrowser-hy -d state/hy.json serve -r /staging/files \
  --listen 127.0.0.1:8080 --base-url= --log stderr --disableExec=true --followExternalSymlinks=false
```

5. 在另一个终端执行 `curl -fsS http://127.0.0.1:8080/health`，预期返回 `{"status":"OK"}`。打开 [本地页面](http://127.0.0.1:8080)，用原账号重新登录。检查个人目录、团队切换、只读限制、隐藏文件、路径规则、旧分享和撤销。验证上传、续传、编辑、预览、压缩下载和重启后登录状态。原站点若使用 `/drive`，将启动参数改为 `--base-url /drive`，健康检查也要加此前缀。沿用旧分享网址需要保持协议、域名、前缀和文件相对路径。
6. 完成副本验收后，再从最终停服备份迁移到全新路径。禁止 Go 和 Rust 同时写同一文件树。旧的 Rust 0.1 试用库应先单独备份，新版首次启动会写入签名密钥，先前未导入的 Go 服务配置需要重新核对。

**回滚**　停止 Rust 服务。只在副本演练时可直接恢复原 Go 服务。若已正式切换，先另存切换后新增和修改的内容，再恢复同一时点的 Go 数据库、配置和文件快照。Rust 新增的账号、授权和分享不会自动同步回旧库。

## 从 Rust 0.4 或 0.5 升级

先完成或取消所有上传，停掉全部实例并备份整个状态目录和文件根目录。0.6 沿用 Rust 状态文件。0.5 起 Redis 按库和目标路径定位上传，0.6 增加分片文件标识和已确认偏移。旧版本的记录不包含这些恢复信息。不要混跑两个版本。各实例应使用一致的绝对路径访问同一份状态文件和文件根目录。升级后用临时文件验证上传、断线续传和下载。

## 意外停机后的检查

1. 先保留状态目录、文件根目录和 Redis 持久化文件的副本。使用原状态文件和根目录启动，不要执行初始化。检查健康接口、账号登录、团队切换和最近创建的分享。
2. 本地单实例的未完成上传在重启后失效，需要从头上传。已存在的文件会保留上一次完整版本。Redis 模式下，只有元数据与共享分片文件都可用且未超时，才能跨重启续传。测试使用 AOF 和 `appendfsync always`。Redis 没有持久化、丢失记录或停机超过空闲时限时，应重新核对目标文件再上传。
3. 客户端先检查 TUS HEAD 的 `Upload-Offset`。收到 423 时稍后重试，收到 404 时先核对目标文件大小及校验和，确认没有成功提交再决定是否重传。不要直接强制覆盖。若分片比已确认偏移更短，服务会拒绝继续写入。保留副本并排查存储与 Redis 的一致性。
4. 程序会在文件写入和目录项更新后请求同步。不同文件系统与存储设备的持久性语义可能不同。文件、JSON 状态、Redis 和外部钩子之间没有全局事务。故障恢复不能替代备份。

## 全新安装

首次初始化会在本机终端显示随机 admin 密码。请妥善保存并在登录后修改。

```sh
umask 077
mkdir -p data state
./filebrowser-hy -d state/hy.json init
./filebrowser-hy -d state/hy.json serve -r data --listen 127.0.0.1:8080
```

显式 `serve` 要求目标库已存在。省略子命令时兼容 Go 快速启动，例如 `./filebrowser-hy -d state/new.json -r data -a 127.0.0.1 -p 8080`。新建库时需要明确指定已存在的根目录，可用 `--username` 和 `--password` 指定首个账号与 bcrypt 哈希。快速启动的 `--noauth` 允许访客直接使用 ID 为 1 的账号，仅用于隔离环境。

## 运行与管理

- 启动配置支持 `-c` 指定 JSON、YAML 或 TOML。省略子命令且未指定配置时，依次查找当前目录、用户主目录及 `/etc/filebrowser` 下的 `.filebrowser.{json,toml,yaml,yml}`。常用选项优先级为命令行、环境变量、启动配置、库内配置、默认值。可用 `FB_DATABASE`、`FB_ROOT`、`FB_ADDRESS`、`FB_PORT`、`FB_BASE_URL`、`FB_TOKEN_EXPIRATION_TIME` 等。默认新库路径为 `filebrowser-rs.json`。
- TCP 支持 `--cert`、`--key` 指定 PEM 证书与私钥。Unix Socket 使用 `--socket /run/user/1000/hy.sock --socketPerm 0660`，与显式 TCP、TLS 选项互斥。审计日志可通过 `--log` 指定文件、stdout 或 stderr。用 `--tokenExpirationTime 2h` 指定会话时长。Rust 会话可跨重启，支持续期、退出及管理员撤销。
- 认证支持 json、proxy、hook 和 noauth。代理模式只允许可信反向代理接入，并由代理覆盖身份请求头。hook 会调用配置的本地程序。JSON 登录支持 reCAPTCHA，需配置 HTTPS 验证主机、站点密钥和私钥。保管好配置与导出文件。
- 图片缓存可用 `--cacheDir state/cache --cacheMaxSizeMB 1024 --cacheMaxAge 720h --imageProcessors 4`。支持流式搜索、文件范围请求、校验和、ZIP 及多种 TAR 压缩、SRT、WebVTT、ASS、SSA。大文件直传和 TUS 分片使用临时磁盘，请为临时文件、目标目录和压缩包预留空间。JSON 请求上限为 1 MiB，字幕上限为 4 MiB，图片预览有输入大小和解码内存限制。
- 默认单实例独占数据库，未完成的本地 TUS 上传在重启后失效。跨实例模式使用 `FB_REDIS_CACHE_URL` 指定支持 GETEX 的 Redis。所有实例必须使用同一个 Rust 状态文件、相同的文件根目录及支持文件锁和原子替换的共享文件系统。Redis 只存上传元数据，分片位于库旁的 `.uploads` 目录，空闲超时为 180 秒。保留 `.lock`、`.transaction` 等配套文件。多实例已在同一 Linux 主机验证，尚未验证跨主机文件系统。
- 数据库由临时文件原子替换，含密码哈希、分享令牌、认证配置、签名密钥和会话，未加密。请限制目录权限并加密备份。数据库、缓存、日志、私钥和前端资源都应位于用户文件树之外。使用区分大小写的文件系统，确保没有不受信任的进程并发替换路径、链接和挂载点。

停服后可用 `config`、`users`、`rules`、`cmds` 管理库。写入管理配置会清除已有会话。导入导出支持 JSON 和 YAML。修改前先备份整个状态目录，尤其是 `users import --replace` 会清空原账号、团队成员关系和分享。以下是只读检查示例。

```sh
./filebrowser-hy -d state/hy.json config cat
./filebrowser-hy -d state/hy.json users find admin
./filebrowser-hy -d state/hy.json rules ls
./filebrowser-hy -d state/hy.json cmds ls
```

配置导入支持在新路径创建库。若要完整保留团队与分享，请用上面的 `migrate`。单独导入 `config` 和 `users` 适用于只需要设置与账号的场景。导出文件包含敏感信息，使用独立且权限受限的目录。Go 的 YAML 导出使用小写字段名，Rust 会在导入导出时转换。签名密钥由目标库管理。

用以下命令生成 CLI 参考和补全脚本。已有的同名文档会更新，建议选择独立输出目录。另支持 `zsh`、`fish` 和 `powershell`。

```sh
./filebrowser-hy docs --out ./generated/cli
./filebrowser-hy completion bash > ./generated/filebrowser-hy.bash
```

## 命令、符号链接和字幕

新库的命令执行和外部符号链接默认关闭。**启用团队隔离会强制关闭两项功能，包括管理员和个人空间。** 如果旧库已保存开启状态，可用上面的演练命令临时覆盖。要永久关闭这两项，请停服后在已备份的库上执行下面的命令。

```sh
./filebrowser-hy -d state/hy.json config set --disableExec=true --followExternalSymlinks=false
```

### 命令执行

- 启动参数支持 `--disableExec=false` 或 `--enable-exec`，环境变量使用 `FB_DISABLE_EXEC`。WebSocket 命令还要求用户具备执行权限，并在用户的命令列表中明确授权相应程序。运行目录由当前用户的目录范围和页面路径决定。
- 未配置 shell 时直接执行程序，支持单引号、双引号和转义。使用本地配置的 POSIX shell（例如 `/bin/sh -c`）时支持管道、输入重定向、覆盖输出和追加输出。各段命令分别校验授权。重定向使用当前目录下的相对路径，并检查文件权限和路径规则。
- 文件事件钩子可通过离线 `cmds` 命令管理。认证 hook 独立于文件事件钩子。只使用受信任的程序和服务账号。程序具有服务进程的系统权限，命令列表无法替代操作系统隔离。

### 外部符号链接

- 开关为 `--followExternalSymlinks`，也支持 `--follow-external-symlinks`、`FB_FOLLOW_EXTERNAL_SYMLINKS` 与库内配置。仅在所有用户目录和链接来源可信时启用。启用后可通过链接读写和分享目录范围外的目标，这也会影响公开分享。
- 指向用户范围内的有效链接可以读取和编辑。编辑文件链接会更新目标，删除或重命名链接只操作链接本身。目录列表对断开的内部链接显示 `invalid_link`。关闭外部链接时，目录列表会省略范围外的链接。
- 特殊文件、写入悬空链接、指向受保护服务文件的链接仍有限制。账号和团队的根目录请使用真实目录。

### 字幕

原样返回 WebVTT。SRT 支持 BOM、不同换行、缺省序号、时间精度归一化、嵌套粗体、斜体、下划线、换行标签及常用颜色。ASS 和 SSA 按 Events 中的 Format 读列，支持自定义列序、说话人、多行、含逗号的对白和注释过滤。按 Go 的 WebVTT 输出规则移除 ASS 特效控制码。每个实例最多同时转换两份字幕，超出时返回 503。缺失事件格式、时间戳错误或没有可转换对白等情况按对照结果返回 500。

## 验收范围和差异

五组测试共对照 603 项结果，包含 80 项通用接口、112 项命令与链接及字幕、229 项完整操作流程、56 项离线管理、126 项并发与边界检查。详见[功能对照、并发压测与已知差异](rust-parity.zh-CN.md)。专项用例在默认关闭、直接执行、配置 shell、团队隔离、继承库内开关及命令行覆盖六种配置下运行，比较 WebSocket 文本、文件变化、HTTP 状态、链接元数据和字幕转换字节。

WebSocket 不将原始输入作为任意 shell 脚本执行，不支持命令替换、环境变量展开或任意脚本语法。每条管道中的所有程序都需要单独授权。shell 和文件钩子通过本机管理命令维护，网页设置不写入这两项。对照测试未穷举全部字幕样式、异常编码、链接链路、命令行选项和错误文本。未使用真实部署数据、真实 reCAPTCHA 密钥进行验收，也未完成公网部署审查和生产环境负载测试。

## 从仓库构建和验证

构建需要 Rust stable、C 编译工具链、Node.js 24 和 pnpm 10.33.4。集成测试和打包需要 Python 3.11+，运行时测试还需要 OpenSSL、Redis 服务端和 redis-cli。可选的 Go 对照测试另需完整 Git 历史、tar 和 Go 1.25+。浅克隆请先执行 `git fetch --unshallow origin main`。测试脚本使用临时目录和本地端口，自行启动和停止测试实例。

```sh
(cd frontend && pnpm install --frozen-lockfile && pnpm run test && pnpm run build)
cargo build --release --locked
cargo fmt --check
cargo clippy --locked --all-targets -- -D warnings
cargo test --locked
python3 tools/test-rust.py
python3 tools/compare-backends.py
python3 tools/compare-compat.py
python3 tools/compare-workflows.py
python3 tools/compare-cli.py
python3 tools/compare-concurrency.py
python3 tools/benchmark.py
python3 tools/test-large.py
python3 tools/soak.py --clients 16 --seconds 5
python3 tools/test-runtime.py
python3 tools/test-recovery.py
sh tools/package-rust.sh
```

`test-rust.py` 构建发布二进制，并核对迁移源文件字节、原密码登录、团队、权限、分享和常用操作。`compare-backends.py`、`compare-compat.py` 和 `compare-workflows.py` 在独立副本上启动原 Go 版和 Rust 版并执行相同的请求。`compare-cli.py` 在临时库中运行管理命令，交叉导入两端导出的配置和账号。`compare-concurrency.py` 检查并发上传、搜索、会话和下载边界。`benchmark.py` 默认在本机执行短时读写压测，前一版本的三轮基线见[对照报告](rust-parity.zh-CN.md#本地压力测试)。长期压力测试、虚拟机内断电与大文件完整参数见[稳定性报告](rust-resilience.zh-CN.md)。`test-runtime.py` 验证认证模式、传输、缓存、外部程序和双实例上传。安装包和 SHA-256 校验文件生成于 `dist/hy/`。
