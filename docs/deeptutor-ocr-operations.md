# Windows OCR 包运行说明

适用范围：Windows 10 x64、系统自带 Windows PowerShell 5.1、包内 CPU ONNX Runtime 1.25.0 与固定 Poppler 26.09.0。本包支持验证码/滑块及单栏印刷体中英文 PNG/JPEG、原生/扫描/混合 PDF；不是完整 Apache Tika，不支持 Office、手写、多栏或公式/表格结构恢复。默认单文档并发，无排队。

## 构建与目录

开发环境需要固定 Go 1.25.0 工具链、CGO 编译器及已按固定清单准备的资源。构建脚本只为当前进程选择该工具链（Go 在未缓存时可能下载它），不改全局设置，不自动下载模型或 PDF 工具。升级编译器或依赖时需重新准备对应许可证、更新版本清单并重验，不能沿用旧版本来源声明。

```powershell
.\build.bat
# 可选：全新输出目录，推荐 ASCII 路径，可含空格，目录不能已存在。
.\build.bat 'C:\OCR packages\ocr-win10'
```

成功输出 `RELEASE_DIR=...`；默认写入 `release/ocr-api-windows-amd64-时间戳`。只使用新目录，不删除已有 release、不把工作区其他文件拷入包。必需资源的存在性、大小和 SHA-256、构建、复制或最终校验任一步失败，退出非零且不发布部分目录。包中包含旧模型、新 PP-OCRv5 检测/识别/字典、完整固定 PDF 运行资源与许可证/来源说明、可校验 manifest 和以下启动脚本。不含教材、个人配置、测试上传体、机器验收报告或日志。

构建器是开发工具；目标机无需安装 Go、Python、Git 或开发机模块目录。分发整个目录，不只复制 `ocr_api.exe`。`manifest.json` 校验完整性而不是数字签名，不证明发布者身份；应通过可信渠道另行核对整个包的哈希。

Windows 的短暂共享锁可能拒绝发布目录的原子重命名。构建器只对 Windows 5/32/33 错误在最多约一秒的重试窗口内重试同一次重命名，服从取消且每次重新检查目标不存在；不会改权限、删除目标或改成递归复制来绕过拒绝。持续锁定仍非零退出，应先查占用和权限，不关闭防护或直接归咎于杀软。

## 启动与配置

在 PowerShell 中：

```powershell
Set-Location 'C:\OCR packages\ocr-win10'
powershell.exe -NoProfile -ExecutionPolicy Bypass -File .\verify-release.ps1
.\start-document.bat
```

在 cmd 中：

```bat
cd /d "C:\OCR packages\ocr-win10"
start-document.bat
```

文档脚本显式启用新能力，同时旧 `/ocr`、`/slide_match`、`/health` 仍保留。只有旧功能时运行 `start-legacy.bat`，此时新 `/version`、`/ocr/document`、`/tika` 返回 503。直接运行 `ocr_api.exe` 不会默认启用文档识别；直接启动是诊断路径，需要自行设置资源和环境，日常使用脚本。

两个脚本都以**包目录**固定模型、字典、ORT 和 PDF 路径，忽略机器遗留的同名模型/ORT 环境变量，不依赖调用方当前目录。默认仅监听 `127.0.0.1:8000`。需要修改端口或限额时，从 `ocr.config.example.psd1` 创建本机 `ocr.config.psd1`，只使用样例中的键和值类型。该文件是 PowerShell 的受限字面量数据，不执行配置命令；未知键、路径覆盖和超范围值会拒绝启动。请勿放密码、模型路径或脚本表达式。

固定 Poppler 的数据查找存在非 ASCII 安装路径兼容问题。文档脚本先验证原目录，再为非 ASCII 路径使用 Windows **已有的 ASCII 8.3 短路径别名**；若卷禁用短名或别名仍含非 ASCII，启动预检会明确失败，请将整个包放到有写权限的 ASCII 目录（例如 `D:\OCR`）。不会修改系统短名策略或替换工具二进制。此限制针对安装/工作路径，不是上传文件名：中文文件名仍只作元数据。私有工作目录固定在包的 `runtime/tmp`，避免用户个人 TEMP 路径含中文导致同样问题；该目录需要写权限和足够空间，不是分发文件。

```powershell
Copy-Item -LiteralPath .\ocr.config.example.psd1 -Destination .\ocr.config.psd1
# 用文本编辑器将 OCR_ADDR 改为合适地址，例如 0.0.0.0:8000。
.\start-document.bat -CheckOnly
```

`-CheckOnly` 只确认校验和与配置，不加载 DLL、不证明 VC 运行库可用或端口可监听。正常启动会在当前窗口前台运行，显示 `document OCR ready` 和监听地址；Ctrl+C 请求退出。不要关闭窗口后假定它是后台 Windows 服务。

## 运行库与网络

包在服务 EXE 同目录放置 ORT 实际导入的四个 app-local VC DLL（MSVCP140、MSVCP140_1、VCRUNTIME140、VCRUNTIME140_1），它们与已固定 Poppler 分发中的 14.51.36247.0 文件完全相同，随原许可证通知一起保存。这可避免仅把它们放 PATH 尾部时被 System32 中较旧版本遮蔽；本机联调会读取自有服务进程的实际模块路径确认它们来自包目录。没有用开发机系统 DLL 临时拼包，也不把此项等同于干净系统已验收。

目标必须是 x64；不能混用 x86/ARM DLL。CPU、OS 与 VC 运行库要求以随包 ORT/Poppler 上游说明为准。运行库缺失时使用 Microsoft 官方 x64 Visual C++ Redistributable；不要从 DLL 下载站随意替换单个系统 DLL，也不要把开发机 System32 全目录拷入包。需要下载链接时使用 Microsoft 官方 [v14 x64 安装器](https://aka.ms/vc14/vc_redist.x64.exe) 及 [说明](https://learn.microsoft.com/en-us/cpp/windows/latest-supported-vc-redist)。本项目不会自动安装系统运行库或修改系统 PATH。

启用外部访问需同时配置监听地址、防火墙及 NAS 到 Windows 的真实路由。服务没有新增身份认证/TLS，不应直接暴露公网。只有经授权时才为专用网络增加受限来源的入站 TCP 规则；本脚本不自动修改防火墙。浏览器/终端关闭、电脑休眠、VPN 和端口冲突均可能让 NAS 断开。持续运行前在 Windows 电源设置中检查交流供电下的休眠策略，不擅自修改全机配置。

```powershell
Get-NetTCPConnection -LocalPort 8000 -ErrorAction SilentlyContinue
curl.exe -i http://127.0.0.1:8000/health
curl.exe -i http://127.0.0.1:8000/version
curl.exe -i -X PUT http://127.0.0.1:8000/tika `
  -H 'Content-Type: application/octet-stream' --data-binary '@C:\OCR samples\page.png'
curl.exe -i -X POST http://127.0.0.1:8000/ocr/document `
  -F 'file=@C:\OCR samples\book.pdf' -F 'return_boxes=true'
```

cmd 的续行符是 `^`，不是 PowerShell 的反引号；也可把 curl 命令写在一行。`/version` 成功应为 `4.0.0-ocr-api`，不是 Apache Tika 的发行版本。DeepTutor 的服务 URL 必须从实际 NAS 容器可达，不能填写指向 NAS 自己的 `127.0.0.1`。

## 期限、日志与排障

默认文件 32 MiB、请求 48 MiB、2500 万像素、20 页 PDF、256 MiB 临时预算、1 个名额、240 秒总预算。临时文件是应用层轮询限制，不是 OS 磁盘硬配额，原生模型内存没有硬隔离。包内 `runtime/tmp` 需可写且空间充足；不要在任务运行时删除其 `ocr-document-*` 私有目录。代理与客户端也须给整份文档留足时间。

| 现象 | 检查 |
|---|---|
| 脚本立即非零退出 | 保留控制台错误，先运行 verify；看缺件/哈希/配置错误的具体路径，不把预检失败当成功启动 |
| DLL loading / initialization routine failed | 确认整个包、x64、ORT 1.25.0、VC 运行库和 OS 条件；`-CheckOnly` 不覆盖实际 DLL 加载 |
| 旧服务启动失败 | 看 `init runtime failed`、`init recognizer failed`；缺 ORT 或旧模型会让进程非零退出 |
| `/health` 200 但新接口 503 | 旧服务可用不代表文档已就绪；确认 Document 模式与 `document OCR unavailable` 的内部原因，修复后重启 |
| PDF 工具缺失或依赖不匹配 | 不只看四个 EXE；完整校验工具、依赖 DLL、数据及版本，不换系统同名工具 |
| 地址已使用 | 先识别占用者，不自动杀其他进程；为本服务选择新端口 |
| 413 / 415 / 422 | 分别是超限、不支持格式、损坏/加密/非空无有效文字；不会以残缺前几页伪装成功 |
| 429 / 504 / 408 | 并发满额（带 Retry-After）、总期限到、请求取消；不要无限重试或提高并发掩盖问题 |

新文档请求有 `X-Request-ID` 与 `document_task` 日志，可关联格式、已知页数、耗时和错误类别。日志不输出原图、Base64 或全文；内部诊断可能包含包/临时路径，应保护访问权限。需要留档时由运维在包外重定向 stdout/stderr，不把日志加入分发包，也不把包含路径的完整日志公开上传。

取消会停止后续页和 PDF 子进程；已进入的原生推理返回前保留名额。240 秒不是强杀原生调用的保证。避免机器休眠造成看似永久请求；先收集任务 ID、状态、时间范围与资源指标，再诊断而不是直接扩大限额。

## 分发与验收边界

许可证全文、依赖来源及固定版本见 `PROVENANCE.md` 和 `licenses/`、`tools/poppler/notices/`。Poppler 及其依赖包含 GPL/LGPL 等不同许可；不能把复制一个许可证文件等同于已经完成对外再分发义务。公开分发前需核对对应源码、补丁及项目自身授权。技术构建包不是法律合规结论。

开发机包内真实启动和故障模拟结果另存于仓库 `docs/deeptutor-ocr-release-validation.json`，不随包收录。没有另一台干净 Win10/VM 的真实记录时，OCR-007 的目标机验收保持未完成；未实际卸载 VC 运行库，不宣称缺 VC 环境通过。NAS/DeepTutor 知识库另由 OCR-008 验证。

本机已实际验证 Document/Legacy/直接 EXE 默认关闭/坏 PDF 后端四个组合，旧 OCR、滑块、图片、原生/扫描/同页混合/跨页混合/空白 PDF 的 JSON 与 Tika 一致；已测试多种缺件、篡改、无效 ORT PE、真实 batch 构建失败均非零退出。这些只是开发机证据，不把当前安装的 VC/字体/系统状态视为另一台电脑已具备的条件。完整包应由目标操作者先执行 verify 和实际启动，再从 NAS 所在网络测试。

OCR-006 的本机 50 文档有界筛查不能代替目标机长期观测。历史曾有 +16 句柄告警，类型/机制尚未归因，失败记录保留；若再触发，在同一存活进程上收集前后句柄类型快照，不宣称永无泄漏。
