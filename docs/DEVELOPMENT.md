# 开发与发布

## 项目结构

| 路径 | 修改内容 |
| --- | --- |
| `app.json` | 应用 ID、版本、中英文名称与描述、发布者、邮箱、帮助链接、beta 状态 |
| `src/app.ts` | 每应用独立的 App Kit 上下文、API 选项和偏好读取 |
| `src/App.vue`、`src/style.css` | 业务界面和样式 |
| `server/app.go` | 业务路由、参数校验和静态资源 |
| `server/platform.go` | TOS 平台会话验证及错误映射 |
| `server/main.go` | 开发入口、systemd socket 和退出生命周期 |
| `packaging/` | 图标、服务单元和安装生命周期脚本 |
| `scripts/`、`tests/` | 初始化、元数据、打包和验证 |

`app.json` 编译进 Go 二进制；前端只打包 ID、版本和名称。打包脚本从同一文件生成 config.ini、语言文件、控制元数据、单元名和安装路径，不需要全仓搜索替换。修改身份或版本后执行 `python3 scripts/sync-metadata.py`，同步并提交两个 npm 文件。

应用框架通过 UI kit 的 `TosAppShell` 提供，只包含标题栏和内容 main。业务组件放在默认插槽中；可用 icon 插槽传入应用图标，contentClass 和 scroll 参数控制内容布局与滚动。标题栏右侧默认预留 180px，长标题截断，620px 以下整页滚动。通用操作图标静态导入 `@lucide/vue`，按需打包。

浏览器公共库使用 App Kit `0.3.2` 的固定版本 Release URL，由 npm 锁文件固定完整性。Go module 同样使用 v0.3.2，由 go.sum 校验。生成的项目无需检出公共库源码。

Go module 名 `tos-checksum-tool` 用于项目内部导入，与 TOS 应用 ID 独立；下游不发布 Go 库时可保留。如果改为自己的模块路径，同时修改 `config.go` 的两个导入位置及测试导入。

## 认证与权限

生产入口默认启用 TOS 模式，没有自动降级为开发模式的路径。`--dev` 仅由本地脚本显式传入；生产 unit 没有该参数，也不监听 TCP。`RequireNonRoot` 检查业务账号，服务启动链全程使用应用账号。

每次 API 请求先执行 `tosapp.Authenticate`，再用本机 `http://127.0.0.1:8181/v2/fileManage/homeList` 验证会话。此只读验证方式来自 batch-rename，具有应用对应平台接口的访问要求。若业务采用其他平台 API，应在 `platform.go` 替换为该接口支持的真实会话验证方式，并保留响应格式与登录状态检查。不能仅凭 Cookie 存在就视为已登录。

会话通过只说明平台当前接受凭据。文件、任务和其他资源的权限仍须由每个业务接口确认；不要直接用应用系统账号访问用户指定的共享路径。本工具用 App Kit 查询当前用户可见的文件，再以请求中的会话和 CSRF 向本机 /v2/fileManage/fileDownload 发起单文件下载。摘要与 NAS 清单共用流式读取和元数据复核。开发模式通过 --files-root 访问本地夹具。响应和日志不输出 Cookie、CSRF 或平台原始正文。平台 URL 由代码固定，不能接收用户指定的转发目标。

前端在会话失效时跳转 `/tos/` 登录页，由平台处理登录后的返回流程。403 时显示权限或来源提示并隐藏应用内容；访问失败后停止业务请求。权限调整后从 TOS 桌面重新打开应用。

## 数据与安装

打包遵循 [TOS Deb 开发指南 §8.4 / §8.12 / §8.14](https://github.com/terramaster-tos/tos-app-pkg-tools/blob/main/TOS%207%20Application%20Development%20Guide/08_Deb_Development.md)：`low_version` 必填，按 [官方 issue #10 回复](https://github.com/terramaster-tos/tos-app-pkg-tools/issues/10#issuecomment-6876407532) 使用 `TOS7.0`，生命周期脚本使用 `#!/bin/bash` 和 0755 权限，服务单元保存在应用的 `init.d` 内。打包时统一脚本、语言和服务配置的 LF 换行。开发脚本 `scripts/dev.sh` 在本机运行。

本次对照[官方 Deb 指南（e8e48a77）](https://github.com/terramaster-tos/tos-app-pkg-tools/blob/e8e48a772465a683c341c38e80bb566ac60d52d2/TOS%207%20Application%20Development%20Guide/08_Deb_Development.md)。生产服务使用平台可见的临时目录与 /var/api，systemd socket unit 创建 0660 套接字，业务进程继承监听描述符。应用中心语言文件按 §8.5 顺序生成 26 个标准语言段，并保留已有的 uk-ua 段。

计算与验证只使用内存。升级时保留旧版本已创建的 data 目录。

安装和升级将 `webui.bz2` 展开到 `webui.next`，验证首页后切换为 `webui`，清理旧资源。TOS 的 HTTP 服务从 `/usr/local/<id>/webui` 提供生产页面，应用后端只处理 API。`--web` 仅用于本地开发/演示，开发脚本指向 dist；生产 service 不传该参数。该目录及其 `.next` / `.previous` 必须是真实目录；展开或首页验证失败时保留现有页面，切换失败时恢复旧目录。断电和整包升级回滚仍需独立验收。

TOS 可能在 deb 配置之后才创建应用账号，账号尚未存在时脚本只注册服务；账号就绪后通过应用中心启用应用。生命周期脚本不创建或删除平台账号。包脚本在 remove 和 purge 时均保留 data、账号和组，清理展开的静态目录及 socket；包管理器移除包内文件。

应用中心可能在包脚本之外继续清理。2026-11-14 的独立 `dev-guide-probe` 0.1.2 在 TOS 7.0.1422 / x86_64 上实测：不勾选“同时删除该应用的所有配置文件”触发 remove，移除 `/usr/local/<id>` 映射而保留卷上 data；勾选时先 remove 再 purge，平台删除实际应用目录及 data，账号和组仍保留。记录位于开发文档的 `tos-app-development-docs/evidence/2026-11-14-lifecycle/`。这是指定环境的夹具结果，派生应用仍需验证自己的业务配置和数据恢复，不承诺应用中心卸载一定保留 data。

派生应用应列出持久配置、业务数据、缓存和外置文件的路径及保留策略。卸载前记录真实安装路径，分别验收保留配置和删除配置后的卸载、重装；共享业务文件不由安装脚本自动清理。

## 自动化与发布

下游可按[可选模板同步](TEMPLATE_SYNC.md)开启公共工具更新 PR。共享打包脚本与业务代码采用不同的更新范围，合并前需完成应用自己的验证。

`.github/workflows/release.yml` 对 main、PR 和手动运行执行测试、构建与打包。推送 `v<版本>` 标签时额外检查真实发布信息、占位图标和版本匹配，所有检查通过后发布 Deb 与 SHA256SUMS。模板自身的示例身份无法通过发布门槛。

本地发布前：

1. 修改 `app.json` 的真实信息和版本，替换 `packaging/icon.svg`，修改业务描述与 `docs/RELEASE_NOTES.md`。
2. 执行 `python3 scripts/sync-metadata.py` 和 `python3 scripts/check.py --release --tag v<版本>`。
3. 完成 README 中的验证，运行 `python3 scripts/check-security.py build/*.deb` 扫描锁定 npm 依赖、双架构 Go 源码和包内二进制。
4. 在 TOS 真机检查安装、桌面入口、登录过期、主题语言、启动停止、升级和卸载后的数据保留。
5. 提交并推送，通过 CI 后为同一提交创建签名标签并推送。新版本使用新标签，已有 Release 不覆盖。

Node 使用 24；Go 打包工具链由 `.go-version` 固定并禁止自动切换；漏洞扫描器版本见 `.govulncheck-version`。依赖更新必须同时提交锁文件，App Kit 的两个浏览器包应保持同一版本。

界面由人工审核。运行 `npm run dev:server` 后，按[界面规范](DESIGN.md)检查标题栏和 TOS 窗口控件留白、长标题、桌面与窄屏滚动、主题语言切换及刷新后的偏好保留、键盘焦点和请求示例。模拟服务断开后检查连接诊断及重新连接，并在 TOS 真机复核实际入口和会话状态。

Linux 的 `scripts/test-service.py` 会安装测试包、创建临时系统账号，再检查真实 systemd 服务；它只允许在隔离的 GitHub Actions Linux runner 中以 root 运行，不能在 NAS 执行。

安装时由 `postinst configure` 检查并创建缺失的应用同名系统组，已有组及 GID 保持不变；组查询或创建失败会终止安装。应用用户仍由 TOS 创建，账号尚未就绪时只注册服务，之后由应用中心启用。服务及 socket 使用同名组，卸载保留该组。Linux 生命周期测试覆盖先安装、后创建用户，且用户主组与应用同名组不同的场景。
