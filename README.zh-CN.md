> **译者说明**：本文为 [schollz/croc](https://github.com/schollz/croc) 官方英文 README（`main` 分支，对应 v11.7.5）的完整中文翻译。全部命令、代码块与命令行示例输出保留英文原文，以便与实际程序输出对照。全部安装命令已于 2027-01-01 逐条实测与核验，核验结果见本 Pull Request 描述。

<p align="center">
  <a href="https://getcroc.com"><img src="web/src/assets/croc.jpg" width="408px" border="0" alt="croc"></a>
  <br>
  <a href="https://github.com/schollz/croc/releases/latest"><img src="https://img.shields.io/github/v/release/schollz/croc" alt="Version"></a>
  <a href="https://github.com/schollz/croc/actions/workflows/ci.yml"><img src="https://github.com/schollz/croc/actions/workflows/ci.yml/badge.svg" alt="Build Status"></a>
  <a href="https://github.com/schollz/croc/actions/workflows/relay-health.yml"><img src="https://github.com/schollz/croc/actions/workflows/relay-health.yml/badge.svg" alt="Relay Status"></a>
  <a href="https://github.com/sponsors/schollz"><img alt="GitHub Sponsors" src="https://img.shields.io/github/sponsors/schollz"></a>
</p>
<p align="center">
  <strong>本项目的未来取决于社区支持。<a href="https://github.com/sponsors/schollz">立即成为赞助者</a>。</strong>
</p>


## 关于

`croc` 是一个让任意两台计算机简单、安全地传输文件与文件夹的工具。据我所知，_croc_ 是唯一同时做到以下**全部**特性的 CLI 文件传输工具：

- 支持**任意两台计算机**之间传输（P2P，失败时回退到中继）
- 提供**端到端加密**（使用 PAKE）
- 便于**跨平台**传输（Windows、Linux、Mac、[浏览器](https://getcroc.com)）
- 支持**多文件**传输
- 支持**断点续传**
- 无需本地服务器或端口转发
- **IPv6 优先**，并回退到 IPv4
- 可**使用代理**，例如 Tor

更多关于 `croc` 的信息，可阅读[我的博客文章](https://schollz.com/tinker/croc6/)或[近期访谈](https://console.substack.com/p/console-91)。

![示例动图](src/install/customization.gif)

## 免安装使用

你可以在 [getcroc.com](https://getcroc.com) 上直接使用 croc，无需安装任何东西。

浏览器版本与 CLI 完全兼容，因此可以在两者之间互发互收文件。

## 安装

你可以下载[适用于你系统的最新版本](https://github.com/schollz/croc/releases/latest)，或直接从命令行安装：

```bash
curl https://getcroc.com | bash
```

安装脚本会将 **croc** 和 **croc-update** 放在同一目录中。独立发布压缩包也同时包含这两个二进制文件。升级方法：

```bash
croc update       # 检查 croc 并在需要时准备更新器
croc-update       # 更新 PATH 中正在使用的 croc
```

更新器会显示已传输字节数的下载进度。每条命令在修改二进制文件前都会询问确认；给每条命令传入 `--yes` 可跳过确认。受保护的目录（如 `/usr/local/bin`）仍可能需要认证：在 Unix 上命令会请求 `sudo` 或 `doas`，在 Windows 上会请求 UAC 授权。可写自定义前缀则无需提权：

```bash
curl https://getcroc.com | bash -s -- -p "$HOME/.local/bin"
```

`croc update --check` 只报告是否有新版本而不安装；`croc-update --check` 检查 `PATH` 中正在使用的 croc。直接使用更新器时会优先选择该可执行文件，包括用户自装的安装（如 `$HOME/go/bin/croc`）。如果 `croc` 不在 `PATH` 中，更新器会安装在自身旁边。使用 `croc-update --path /path/to/croc` 可指定某个安装位置。当 croc 已是最新版时，`croc update` 只打印已是最新版的提示；有新版本时，它会确保更新器就绪并打印 `Run: croc-update`。`croc upgrade` 是 `croc update` 的别名。这两个二进制文件都不会覆盖自身，也不会自动降级到更旧的版本。

如果旧版 `croc update` 报告当前运行的可执行文件不可写，请运行一次安装脚本以获取这一对工具；之后即可使用上述命令升级。手动解压的独立压缩包无需安装器注册。由包管理器安装的版本应使用其对应的包管理器升级。

当 CLI 发送或接收传输时，最多每 24 小时在后台检查一次是否有新版本；检查结果会在传输完成后显示。后台检查中的网络与发布服务故障会被忽略；`--quiet` 可抑制提示。设置 `CROC_DO_CHECK=0` 或 `CROC_NO_UPDATE_CHECK=1`（`CROC_NO_UPDATE_CHECK` 可取 `1`、`0`、`true`、`false`），或运行 `croc --no-update-check send [filename]`，可跳过检查。若要持续跳过，可导出 `CROC_NO_UPDATE_CHECK=1`，或在使用 `--no-update-check` 的常规发送/接收命令中加上 `--remember`。`--remember` 会保存本次运行的可复用设置（包括接收码），并替换之前的设置；两端分别记忆。通过 `--ip` 传入的发送者地址仅对本次接收生效。

> **译者核验注（2027-01-01）**：以下各平台的安装命令均已逐条核验，绝大多数软件源已同步到 `11.7.5`。

### 在 macOS 上

使用 [Homebrew](https://brew.sh/)：

```bash
brew install croc
```

使用 [MacPorts](https://www.macports.org/)：

```bash
sudo port selfupdate
sudo port install croc
```

### 在 Windows 上

可以用 [Scoop](https://scoop.sh/) 或 [Chocolatey](https://chocolatey.org/) 安装最新版本：

```bash
scoop install croc
```

```bash
choco install croc
```

### 在 Debian 和 Ubuntu 上

[pkg.haus 软件源](https://pkg.haus/)提供第三方 Debian 软件包。运行以下命令前，请先按其说明配置仓库与受支持的发行版：

```bash
sudo apt install croc
```

对于包含上游 `.deb` 下载的版本，可从[发布页面](https://github.com/schollz/croc/releases)下载与 `dpkg --print-architecture` 匹配的文件。将下面的 `VERSION` 和 `ARCH` 替换为所下载文件名中的值：

```bash
sudo apt install ./croc_VERSION-1_ARCH.deb
```

这种「下载本地包安装」的方式也适用于仓库中未提供 croc 的较旧 Debian 和 Ubuntu 版本。它不会添加 APT 源；升级时下载新包重新安装即可。

### 在 Fedora 和 openSUSE 上

对于包含上游 `.rpm` 下载的版本，从[发布页面](https://github.com/schollz/croc/releases)选择与 `rpm --eval '%{_arch}'` 匹配的文件。将 `VERSION` 和 `ARCH` 替换为所下载文件名中的值：

```bash
sudo dnf install ./croc-VERSION-1.ARCH.rpm
# 在 openSUSE 上：
sudo zypper install ./croc-VERSION-1.ARCH.rpm
```

这些下载包会安装 CLI、手册页、许可声明和 Shell 补全文件；它们依赖 `ca-certificates`，不会启动后台服务。请通过包管理器升级它们；`croc update` 不会改动由包管理器拥有的二进制文件。支持的架构与校验方式见 [Linux packaging](packaging/README.md)。

### 在 Arch Linux 上

使用 `pacman` 安装：

```bash
pacman -S croc
```

### 在 Termux 上

使用 `pkg` 安装：

```bash
pkg install croc
```

### 在 Linux、macOS 与 Windows 上通过 Conda 安装

可以用 [`pixi`](https://pixi.sh/) 从 [conda-forge](https://github.com/conda-forge/croc-feedstock) 全局安装：

```bash
pixi global install croc
```

或用 [`conda`](https://docs.conda.io/projects/conda/) 安装到指定环境：

```bash
conda install --channel conda-forge croc
```

### 在 Linux、macOS 上通过 Docker 安装

将下面这个单行函数加入 `~/.profile`（适用于任何符合 POSIX 的 Shell）：

```bash
croc() { [ $# -eq 0 ] && set -- ""; mkdir -p "$HOME/.config/croc"; docker run --rm -it --user "$(id -u):$(id -g)" -v "$(pwd):/c" -v "$HOME/.config/croc:/.config/croc" -w /c -e CROC_SECRET docker.io/schollz/croc "$@"; }
```

也可以直接粘贴到终端中，仅对当前会话生效。首次运行时 Docker 会拉取镜像。通过 Docker 使用 `croc` 时，只能在当前目录及其子目录中操作。

### 从源码构建

如果你愿意，可以[安装 Go](https://go.dev/dl/) 并从源码构建（需要 Go 1.27.3+）：

```bash
go install github.com/schollz/croc/v11@latest
```

### 桌面端

社区制作的桌面应用：

- [CrocApp](https://github.com/bakirgdev/CrocApp) —— 非官方原生 SwiftUI 应用，支持 Mac、iPhone 和 iPad（[App Store](https://apps.apple.com/app/crocapp/id6805675003)）；在进程内嵌 croc 实现发送/接收、二维码、分享面板与中继托管。

## 用法

发送文件只需：

```bash
$ croc send [file(s)-or-folder]
Sending 'file-or-folder' (X MB)
Code is: code-phrase
```

然后在另一台电脑上接收该文件（或文件夹）：

```bash
croc code-phrase
```

文件夹传输默认包含 Git 仓库元数据（`.git`），无需额外选项，并按常规方式处理确认与覆盖。路径中包含 `.ssh` 或 `.gnupg` 组件（含大小写变体）的情况仍会被拒绝。

该口令短语用于建立[密码认证密钥协商（PAKE）](https://en.wikipedia.org/wiki/Password-authenticated_key_agreement)，生成收发双方用于端到端加密的密钥。

### 用 `croc ssh` 共享终端

在 Linux、macOS、FreeBSD 或 OpenBSD 上，可启动共享终端：

```bash
croc ssh
```

主机端会分别收到「读写」与「只读」参与者的六词邀请码。在 Unix 上，参与者可用 croc 打印的命令加入，避免邀请码出现在进程列表中：

```bash
CROC_SECRET='six-word-invitation' croc ssh
```

所有人会看到同一个持久终端。多个读写参与者都可以输入；只读参与者会收到同样的输出，但其输入会被丢弃。

这不会暴露 SSH 守护进程，也不需要账号、公网 IP、入站端口或 SSH 密钥配置。邀请码用于认证一条临时的 Tailcat WireGuard 路径，并固定一个临时 SSH 主机密钥。当无法建立直连路径时，Tailcat 会使用 DERP；若 Tailcat 本身不可用，客户端会重新认证，并通过普通 croc 中继承载这条已固定的 SSH 流。远程命令、端口转发与 SFTP 均被禁用。任何拿到邀请码的人都会获得其旁边标注的角色，直到主机停止，因此请把两个邀请码都当作机密对待。

协议、重连、平台、中继与威胁模型细节见
[SSH 共享设计与安全指南](src/docs/SSH_SHARING.md)。

### 自定义与选项

#### 加密临时存储

当不便立即点对点传输时，`croc` 可以将普通文件以客户端加密密文的形式上传：

```bash
croc store [file1] [file2]
croc store --downloads 3 --expiration 3d [file1] [file2]
croc store --url https://files.example.com [file1] [file2]
```

旧的 `croc send --store` 语法仍然支持，并可使用 `--store-downloads`、`--store-expiration` 与 `--store-url` 选项。

该命令会打印一个浏览器链接和一个 CLI 令牌。传输会在所选有效期（自上传成功完成起算）或配置的接收者数量全部下载、认证并校验完每个文件后失效，以先到者为准。有效期默认为 1 天，可取整数分钟（`m`）、小时（`h`）、天（`d`）或周（`w`）；下载次数默认为 1。两项均受服务器策略约束。运行不带参数的 `croc` 并在提示符处粘贴令牌即可接收。在自动化场景中，可避免让令牌出现在进程列表里：

```bash
CROC_STORE_TOKEN='croc-store-v1....' croc --out ./downloads
```

浏览器链接格式为 `https://host/s/id#v1.decryption-key`。解密密钥位于 `#` 之后，因为 URL 片段不会包含在 HTTP 请求中，因此存储服务只知道不透明的传输 ID，而拿不到密钥。但完整链接仍是机密：任何持有它的人都能解密文件并占用一次允许的下载次数。

传输仍然有效期间，发送者可用本地保存的撤销凭证将其删除：

```bash
croc --revoke [transfer-id]
```

存储模式是可选启用的，与 croc 常规的即时中继传输相互独立。可通过 `croc store --url`（或 `croc send --store --store-url`）或 `CROC_STORE_URL` 选择自托管服务。协议、隐私、限制与部署细节见[存储传输设计与运维指南](src/docs/STORED_TRANSFERS.md)。

#### 在 Linux 或 macOS 上使用 `croc`

在 Linux 和 macOS 上，发送与接收流程略有不同，以避免[通过进程名泄露口令](https://nvd.nist.gov/vuln/detail/CVE-2023-43621)。你需要把口令作为环境变量传给 `croc`。例如，用口令 `***` 接收：

```bash
CROC_SECRET=*** croc
```

对于单用户系统，可以运行以下命令永久启用默认行为：

```bash
croc --classic
```

#### 自定义口令短语

默认口令由三个单词组成，从内置的 7,223 个不重复小写英文词条中均匀选取，每个词至少三个字母且不含连字符。该词表合并了 Google 英文无脏话 medium 与 short 列表；[来源与校验和](src/codephrase/wordlists/README.md)包含在仓库中。原有的 EFF 口令仍被接受。

若要改成三组各八个随机小写字母而不是单词：

```bash
croc send --letters [file(s)-or-folder]
```

也可以用自定义口令发送（至少 6 个字符）：

```bash
croc send --code [code-phrase] [file(s)-or-folder]
```

公共中继来自 `relays.getcroc.com` 的 TXT 记录；口令的 SHA-256 哈希对列表长度取模来选定其中一个。新生成的发送端会缓存一个健康的中继，并选择一个映射到该中继的口令。如果 DNS 解析失败，croc 会使用 `1.getcroc.com:9009` 到 `4.getcroc.com:9009`。显式设置中继/IP 与仅本地传输会绕过发现。分享链接包含所选中继，因此在目录更新后仍可正常工作。

#### 用 `--confirm` 核对验证词

使用 `croc --confirm send file.txt` 或在接收时运行 `croc --confirm`，可要求双方在传输文件前比对两个验证词。任意一方启用即可；浏览器端提供 **Require confirmation** 选项。请通过可信通话或其他独立认证渠道按顺序核对两个词，然后在两台设备上确认。该机制将 [RFC 6189](https://www.rfc-editor.org/rfc/rfc6189.html#section-7) 中 ZRTP 的短认证字符串（SAS）适配到 croc 的 PAKE。`--yes` 不能绕过确认，重连时需要重新核对。双方客户端都必须支持此功能；存储传输不支持。

#### 无提示直接覆盖

要自动覆盖文件而不再询问，使用 `--overwrite` 选项：

```bash
croc --yes --overwrite <code>
```

#### 无提示保留两个文件

要保留已有文件，并以新名称（例如 `video (1).mkv`）接收传入文件，使用 `--rename` 选项：

```bash
croc --yes --rename <code>
```

#### 排除文件夹

使用 `--exclude` 选项并给出逗号分隔的排除项，可排除不需要发送的路径。它会对每个文件的相对路径做大小写不敏感的**子串**匹配，路径中任意位置包含给定字符串的都会被排除：

```bash
croc send --exclude "node_modules,.venv" [folder]
```

如果你需要排除某一个具体文件而不是所有包含该子串的路径（例如两个不同深度的文件同名，只想排除其中一个），请改用 `--exclude-file`。它接收逗号分隔的相对路径并做**精确**匹配：

```bash
croc send --exclude-file "subfolder/image.jpg" [folder]
```

使用 `croc send --git [folder]` 可应用嵌套的 `.gitignore` 规则，包括同时使用 `--zip` 时。Croc 在进入目录前会先检查显式排除项，并在深入嵌套仓库时保持父级规则有效。

即使 Git 设置了 `core.ignorecase=true`，Croc 仍**区分大小写**地匹配模式。例如 `*.log` 仍会发送 `DEBUG.LOG`。Croc 只读取常规 `.gitignore` 文件；它会跳过符号链接的忽略文件，也不会查询 Git 索引、`.git/info/exclude` 或全局 Git 设置。匹配忽略规则的已跟踪文件同样会被排除。

#### 使用管道：stdin 与 stdout

可以通过管道向 `croc` 输入：

```bash
cat [filename] | croc send
```

也可以将接收结果输出到 `stdout`：

```bash
croc --yes [code-phrase] > out
```

#### 发送文本

发送 URL 或短文本：

```bash
croc send --text "hello world"
```

#### 发送多个文件

直接列出多个文件和/或文件夹即可：

```bash
croc send [file1] [file2] [file3] [folder1] [folder2]
```

#### 显示二维码

显示二维码（供移动设备使用）：

```bash
croc send --qr [file(s)-or-folder]
```

二维码会打开 `https://getcroc.com/?code=...`，网页客户端将自动以仅接收模式连接。`croc send` 也会把同一地址打印为 "Or open"。`--web-url` 或 `CROC_WEB_URL` 可把 `https://getcroc.com` 替换为自托管 croc-web 站点的源地址；这与 `CROC_STORE_URL` 不是同一个设置。

也可以把同样的浏览器链接粘贴到 CLI 中，包括 localhost 链接：

```bash
croc 'https://getcroc.com/?code=stylus-timothy-tomorrow'
croc 'http://localhost:9014/?code=carroll-fitted-jam'
```

为避免链接出现在进程列表中，可使用接收码提示符或 `CROC_SECRET`。自托管链接会自动加载站点的中继设置；显式指定的中继与口令选项优先级更高。

#### 使用代理

加上 `--socks5` 即可通过代理发送文件：

```bash
croc --socks5 "127.0.0.1:9050" send SOMEFILE
```

中继主机名由代理解析，因此客户端无需可用的 DNS 服务器即可连接中继。`host:port`、`socks5://host:port` 和 `socks5h://host:port` 都会使用代理侧的中继 DNS。若本地 DNS 不可用，请为代理本身使用 IP 地址。两端都需要设置 `--socks5`（或使用 `SOCKS5_PROXY` 环境变量）。

对于只允许代理流量的网络，发送端可使用 `--transport relay`，让文件数据走支持 SOCKS5 的中继传输。浏览器客户端会通过浏览器的代理设置连接其 WebSocket 网关；原生 CLI 选项不会配置浏览器。

### 数据传输选择

原生 CLI 默认使用 `--transport auto`。在常规三词口令 PAKE 握手之后，两个兼容的原生客户端会创建与 PAKE 绑定的 Tailcat 节点身份，并通过进程内的 Tailscale 用户态 WireGuard 网络建立一条或多条 TCP 流。Magicsock 先从 DERP 启动，一旦 NAT 穿透成功就将连接升级为直连 UDP 路径。如果对方是浏览器、旧版客户端，或 Tailcat 建立失败，两端会使用 croc 既有的中继数据端口。公开写法 `--transport derp` 仍被保留；在严格模式下它要求 Tailcat 支持并禁用 croc 中继回退。公共 DERP 为尽力而为，可能应用公平性限制；参见 Tailscale 的 [DERP 参考](https://tailscale.com/docs/reference/derp-servers)与[性能指南](https://tailscale.com/docs/reference/troubleshooting/poor-performance-tailnet)。


#### 实验性后量子密钥交换

实时传输默认使用 `--pake auto`：当双方都声明支持时采用 P-384/ML-KEM-1024 混合方案，对旧版对端则使用 SPAKE2 with P-384。

要强制使用后量子算法，只需在任意一端启用，另一端保持 auto 即可：

```bash
croc --pake pq send file.txt
croc --pake pq
```

浏览器端为实时传输提供 **Require post-quantum key exchange (experimental)** 选项。接收链接与二维码会保留这一要求。`--pake pq` 会拒绝不支持 PQ 的对端，且 PQ 交换失败时不会回退重试 SPAKE2。使用 `--pake spake2` 可强制经典交换。加上 `--confirm` 可在共享文件名或内容前核对验证词。

此模式实现的是未经审计的草案协议，仅支持实时文件/文本传输；SSH 与存储传输仍沿用原有协议。握手绑定、确认与实现限制见[握手规范](src/pakekey/PQ.md)。

#### 更换加密曲线

通过 `--curve` 选项为加密选择不同的椭圆曲线：

```bash
croc --curve p521 <codephrase>
```

#### 更换哈希算法

使用 `imohash` 算法可以更快地进行哈希计算：

```bash
croc send --hash imohash SOMEFILE
```

#### 剪贴板选项

默认情况下，口令短语会被复制到剪贴板。禁用方法：

```bash
croc --disable-clipboard send [filename]
```

若要复制包含口令环境变量的完整命令（在 Linux/macOS 上很有用）：

```bash
croc --extended-clipboard send [filename]
```

这会复制类似 `CROC_SECRET="code-phrase" croc` 的完整命令（包含所有中继/口令选项）。

#### 静默模式

抑制所有输出（适合脚本与自动化）：

```bash
croc --quiet send [filename]
```

#### 自托管中继

可以运行自己的中继：

```bash
croc relay
```

默认使用 TCP 端口 9009–9013。可以自定义端口（例如 `croc relay --ports 1111,1112`），但至少需要 **2** 个端口。

每个中继端口总共允许 64 个未完成的握手，且每个来源 IP 最多 32 个。客户端必须在 60 秒内发送第一条完整协议消息，并在 5 分钟内完成握手。croc 会自动发送第一条消息；这些时限不会限制已认证的发送者等待接收者的时间，也不会限制传输本身的时长。既有的房间与连接超时仍然适用。

可用 `--max-pending-handshakes`、`--max-pending-handshakes-per-source`、`--first-message-timeout` 和 `--handshake-timeout` 调整这些限制；对应的环境变量为 `CROC_MAX_PENDING_HANDSHAKES`、`CROC_MAX_PENDING_HANDSHAKES_PER_SOURCE`、`CROC_FIRST_MESSAGE_TIMEOUT` 和 `CROC_HANDSHAKE_TIMEOUT`。所有值必须为正数；总数限制与总超时始终约束每来源配额与首条消息超时。

位于同一 NAT 或代理后的用户共享来源配额，包括通过同一 croc-web 桥接连接的浏览器用户。把每来源上限提高到总上限会取消「单个来源占满连接池」的保护。这些并发握手限制独立于来源与房间加入速率限制。快速准入令牌同样使用有上限的握手池；多个来源 IP 仍可能将其占满。

每个中继端口最多保留 128 个等待第二个对端的房间；达到上限时，会丢弃最早的等待房间以容纳新房间。房间加入也受速率限制：在滑动的一分钟窗口内，每个来源 IP 每分钟最多 30 次、每个房间最多 30 次。可用 `--max-rooms-open`、`--source-join-limit`、`--room-join-limit` 和 `--join-limit-window`（或 `CROC_MAX_ROOMS_OPEN`、`CROC_SOURCE_JOIN_LIMIT`、`CROC_ROOM_JOIN_LIMIT` 与 `CROC_JOIN_LIMIT_WINDOW`）调整；所有值必须为正数。

使用自托管中继发送文件：

```bash
croc --relay "myrelay.example.com:9009" send [filename]
```

通过 `--web-url` 或 `CROC_WEB_URL` 把打印的接收链接和二维码指向你的 croc-web 站点。这里指的是网站源地址，不是 `CROC_STORE_URL`。

```bash
croc --relay "myrelay.example.com:9009" --web-url "https://mycroc.example.com" send [filename]
```

#### 用 Docker 自托管中继

也可以用 Docker 运行中继：

```bash
docker run -d -p 9009-9013:9009-9013 -e CROC_PASS='YOURPASSWORD' docker.io/schollz/croc
```

使用自定义中继发送文件：

```bash
croc --pass YOURPASSWORD --relay "myreal.example.com:9009" send [filename]
```

要使用自定义端口，可设置 `CROC_PORTS`（逗号分隔）或 `CROC_PORT`（起始端口）：

```bash
docker run -d -p 9010-9011:9010-9011 -e CROC_PORTS='9010,9011' -e CROC_PASS='YOURPASSWORD' docker.io/schollz/croc
```

#### Web 客户端

[`web/`](web/) 中的 React/Vite 客户端可以发送和接收多个文件，并加入由普通 CLI 对端托管的 `croc ssh` 会话。文件与文本传输使用原生 TypeScript 与浏览器 API，无需 WebAssembly。生产客户端与独立的 SSH WebAssembly 运行时仅打包在独立的 `croc-web` 服务器中，使生成的资源与 Web 服务器代码不进入跨平台的 `croc` 二进制。每个发布版会单独发布 Linux amd64 的 `croc-web` 构建。它同时提供网站与同源 WebSocket 中继：

```bash
croc-web getcroc.com
```

默认绑定 `127.0.0.1:9014` 以供 HTTPS 反向代理使用。`/` 提供网站，`/ws` 桥接到通过 `relays.getcroc.com` TXT 发现的中继。本地开发时，`croc-web localhost:5173` 绑定并服务于 `localhost:5173`。在网站地址之前使用 `--bind`、`--relays` 和 `--ports` 可自定义本地监听或上游 croc 中继。

运行 `make build-web` 可生成被忽略的生产资源并构建本地服务器。前端开发、自定义中继与反向代理说明见 [`web/README.md`](web/README.md)。

## 部署

### Disco

[Disco](https://disco.cloud/) 用于部署。根目录的 [`Dockerfile`](Dockerfile) 与 [`disco.json`](disco.json) 从同一镜像构建 `croc-web` Web 客户端与 `croc` TCP 中继，作为两个 Disco 服务运行。
Disco 通过 HTTPS 提供网站，同时直接以 TCP 端口发布中继端口 9009–9017。

用以下命令设置部署环境变量：

```bash
disco env:set \
  SITE_URL=yoururl.com \
  CROC_RELAY_PORTS=9009,9010,9011,9012,9013,9014,9015,9016,9017 \
  CROC_PASS=yourpass \
  --project croc
```

`SITE_URL` 必须是不带 `https://` 的公开网站主机名。如果项目名不是 `croc`，请相应修改。`web` 服务将名为 `croc-store` 的卷挂载到 `/www/croc/storage`，这也是其配置的 `--store-dir`，因此存储的密文与元数据在容器替换与重新部署后仍能保留。`web` 服务还保留了已发布的 TCP 端口 9020，并将其映射到未使用的容器端口 65535。这一有意为之的端口冲突使 Disco 在启动替代服务前先停止原先占用该卷的 Web 服务，避免并发访问存储。端口 9020 不承载任何应用流量，应始终被服务器防火墙阻断。

每次部署可单独设置存储上传策略而无需修改 `disco.json`：

```bash
disco env:set \
  CROC_STORE_CREATE_RATE=60 \
  CROC_STORE_ACTIVE_UPLOADS=10 \
  CROC_STORE_UPLOAD_TIMEOUT=5m \
  CROC_STORE_TRUSTED_PROXY=VERIFIED_PROXY_IP/32 \
  --project croc --disco YOUR_DISCO_HOST
```

把代理占位符替换为 croc 看到的 socket 源地址。使用 Docker Swarm 路由时，这可能是 `docker network inspect disco-main` 显示的 `lb-disco-main` 端点，而非 Caddy 的容器地址。请在每台实例上核实该地址，并在 Docker 网络变更后再次核实。Caddy 的正常转发配置会提供 `X-Forwarded-For`；请确认不同外部客户端仍被区分开，且伪造的入站请求头无法决定其计费 IP。不要编辑 Disco 生成的 Caddy 配置，也不要为绕过不匹配而信任整个私有网络。

上面的值是部署覆盖项；croc 的默认值仍为每小时 5 次创建尝试、每个 IP 2 个未完成的上传。`CROC_STORE_DOWNLOADS` 控制每个链接的下载次数，不会提高上传限制。超时、清理与速率限制响应行为见[存储传输运维指南](src/docs/STORED_TRANSFERS.md)。

`CROC_RELAY_PORTS` 中的端口必须与 [`disco.json`](disco.json) 中 `relay` 服务的 `publishedPorts` 条目一致；不要包含 Web 服务仅用于部署的端口 9020。Disco 无法根据环境变量生成主机端口映射。同时请确保中继 TCP 端口在服务器防火墙或云安全组中已放行。

## 致谢

`croc` 历经多次迭代发展，感谢所有贡献！特别感谢：

- [@warner](https://github.com/warner) 提供[灵感](https://github.com/magic-wormhole/magic-wormhole)
- [@tscholl2](https://github.com/tscholl2) 提供[加密要点](https://gist.github.com/tscholl2/dc7dc15dc132ea70a98e8542fefffa28)
- [@skorokithakis](https://github.com/skorokithakis) 提供[双连接代理思路](https://www.stavros.io/posts/proxying-two-connections-go/)

以及更多 contributors！
