# TOS 校验和工具

面向 TOS 7 的 NAS 文件校验工具，基于 Vue 3、TypeScript、Go 和 TOS App Kit。支持中文 / English、浅色 / 深色，以及跟随 TOS 的显示设置。

## 功能

- **多算法**：SHA-256（默认）、SHA-512、SHA-384、SHA-224、SHA-1、MD5。一次读取文件计算所选算法。
- **多文件**：通过 NAS 文件对话框跨目录添加文件，逐项显示大小、校验和、错误，可复制摘要或取消计算。
- **生成清单**：全部计算成功后，下载 `checksums.sha256sum` 等 GNU 格式清单。每次导出一种算法，可分别导出多份。
- **验证清单**：打开 NAS 清单，或粘贴清单内容并指定 NAS 基准目录；显示一致、不一致、文件缺失或读取失败。
- **只读处理**：文件按 1 MiB 块读取；不修改原文件、不在 NAS 自动写入清单、不持久保存任务和摘要。

MD5 和 SHA-1 用于兼容旧清单，新清单推荐 SHA-256。

文件、清单、凭据及浏览器偏好的使用和保留方式见[隐私说明](docs/PRIVACY.md)。

## 清单格式

遵循 [GNU Coreutils 的非标签格式](https://www.gnu.org/software/coreutils/manual/html_node/cksum-general-options.html)：摘要、空格、文本空格或二进制 `*` 标记、相对文件名。支持空行、`#` 注释、UTF-8 BOM、CRLF、大小写十六进制摘要和 GNU 文件名转义；清单中的文件路径必须位于基准目录内，拒绝绝对路径、`..`、重复目标和标准输入 `-`。仅支持 GNU 文本格式，不支持 BSD 标签、SFV 或 NUL 分隔格式。

```text
ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad  example.txt
```

导出基准是所选文件的公共父目录，文件列表下方会显示该目录。将下载清单放进这个目录，再使用 `sha256sum -c checksums.sha256sum`（或相应算法命令）验证。验证 NAS 清单时，默认以清单所在目录为基准；粘贴模式由用户选择基准目录。清单上限 4 MiB / 10,000 项，遇到无效行会整体拒绝，避免漏验。

## 安装与首次验证

在 TOS 应用中心手动安装对应 NAS 架构的 Deb，启用后从桌面打开「校验和工具」。普通用户需由管理员授予应用访问权限。
在共享目录放入内容为 `abc` 的三字节文件（无换行），添加该文件并计算 SHA-256，结果应与上例相同。下载清单，放回同一目录，在「验证清单」中打开它，应显示一致。

本版候选包已在 TOS 7.0.1773（x86_64）通过应用中心手动安装，服务自动启动。从桌面打开文件选择器成功。选择删除配置卸载后，两处 systemd socket 软链接均已清除。ARM64 尚未在真机验证。

## 本地开发

需要 Node.js 24、Python 3.10+ 和 `.go-version` 指定的 Go。

```sh
npm ci
npm run build
npm run dev:server -- --files-root /absolute/path/to/test-files
```

打开 http://127.0.0.1:18947 。开发模式只监听 loopback；`--files-root` 必须显式指定具体目录，后端会解析该配置路径；省略时文件选择器没有可用根目录。业务读文件时逐级拒绝符号链接，包括中间目录。开发 UI 热更新可另开终端执行 `npm run dev`。

## NAS 权限

生产只使用 Unix socket 和 TOS 应用代理。每次请求验证会话、CSRF 与来源；文件选择器按当前用户的共享目录列出文件。计算校验和和打开 NAS 清单时，后端使用同一请求的凭据调用 TOS HTTP 文件下载接口，在 NAS 上分块处理返回的原始字节。应用服务账号无需共享目录的文件系统读权限。

文件范围沿用 App Kit v0.3.2 的 `/VolumeN/<share>`。读取前后均查询 TOS 文件信息，并核对实际字节数、文件大小和平台提供的修改时间；平台报告大小或时间变化时返回错误。平台元数据无法识别大小和修改时间均相同的替换，持续写入的文件请先停止写入再校验。

每个服务同时最多执行两次文件计算。任务逐文件请求，无后台持久任务；页面关闭或取消会终止当前请求，代理对断开的转发行为还需在 NAS 实测。长请求最多 24 小时，平台代理可能另有限制。超过平台超时时请重试或分批处理。应用授权依赖 TOS 网关，实际 socket 权限须随安装验收。

## 测试与打包

```sh
npm test
go vet ./...
npm run build
python3 scripts/build-package.py amd64
python3 scripts/build-package.py arm64
python3 scripts/verify-package.py build/checksum-tool_0.2.1_*.deb
```

安装包为 `build/checksum-tool_0.2.1_{amd64,arm64}.deb`。本地测试覆盖算法已知向量、GNU 清单互操作、路径边界、符号链接、取消、认证、请求校验和打包结构。Linux systemd 生命周期由 CI 验证。不同用户的文件权限、代理长请求、HTTPS 和 TNAS Mobile 尚待专项验收。Mobile 入口保持模板默认关闭。
