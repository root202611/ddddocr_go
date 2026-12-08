# OCR-006 资源控制与异常验证

本单在 OCR-005 的图片及原生/扫描/混合 PDF 功能上验证异常链路，不新增文档格式或解析接口。默认仍关闭文档能力。开发机数据不能代替 OCR-007 的干净 Windows 分发验证或 OCR-008 的实际 NAS/DeepTutor 验收。

## 任务日志

`POST /ocr/document` 和 `PUT /tika` 每次请求生成服务端任务 ID，通过 `X-Request-ID` 返回。忽略客户端同名头，不以文件名、查询参数或识别内容构造 ID。正常返回、拒绝、取消和已捕获 panic 都输出一条 `document_task` JSON 日志，字段如下：

| 字段 | 含义 |
|---|---|
| `task_id` | 服务端生成的关联 ID |
| `route` | 注册的路由模板，不是原始 URL |
| `format` | 按文件签名检测的 `png`、`jpeg`、`pdf` 或 `unknown` |
| `pages` | 已知页数；检查前失败为 0，不表示成功空文件 |
| `duration_ms` | 请求进入 Handler 到返回前的总耗时，包含上传、处理、清理及响应写入 |
| `status` | 服务端写入的 HTTP 状态，不保证断开的客户端实际收到响应 |
| `kind` | `success` 或域错误类别 |
| `diagnostic` | 仅内部/基础设施错误的受限诊断；不面向客户端 |

响应和日志可按 `task_id` 关联。PDF 在元数据检查后已经知道页数时，后续失败仍记录该数；这不会向客户端返回部分页面。入场前 429/503、未读完的请求或未知格式可记录 `unknown`/0。

日志不写请求体、Base64、文件名、完整查询字符串、识别文字及结果 JSON。新上传路由不重复使用 Gin 默认请求日志；其他路由日志也省略查询字符串。输入解析器错误可能引用原始字节，因此不记录它们的原始 cause。捕获 panic 时不记录 panic 值或请求转储，返回安全的 500；清理完成后释放名额。内部模型/文件系统诊断保留有界的原因链，可能包含服务端资源路径，应按内部运维日志保护。

## 限制与取消

基础限额见 [规格](deeptutor-ocr-spec.md#5-配置与硬上限)：32 MiB 文件、48 MiB 原始请求、2500 万像素、20 页 PDF、256 MiB 临时预算，默认 1 个文档名额、无等待队列、240 秒总预算。配置可以收紧，不通过增加队列掩盖过载。

- 两个入口共享名额，满额立即 429，`Retry-After: 1`。未启用或后端不可用返回 503；`/version` 检查就绪但不占名额。
- 限额在读取/解码/渲染相应阶段检查。临时文件增长采用应用层轮询和退出后复查，不是 OS 磁盘硬配额；推理进程内存也没有 OS 硬隔离。
- 上传使用真实 socket read deadline，不只有超时 context。期限覆盖上传，过期为 504；期限未到的客户端取消归为 408。断开的客户端不一定能收到该状态。
- PDF 子进程由 Windows Job 管理；取消会终止并等待进程树退出，随后清理私有工作目录。
- 已进入的原生推理无法安全强杀。它返回前仍占名额；取消后不启动后续页。240 秒预算不是强杀原生调用或保证所有客户端恰在 240 秒收到响应的承诺。
- 当前页 PNG 解码后、OCR 前移除；响应不持有栅格。成功处理在慢响应传输前释放文档名额。文档响应另设有界 write deadline，不改变旧接口读取期限。
- 图片与 PDF 的最终结果组装均重新检查取消；不能在已观察到取消后返回组装成功的结果。

## 自动测试

纯逻辑/HTTP 测试不加载真实 OCR 模型。新增 `internal/http/handler/resource_controls_test.go` 贯穿两个入口，复用前序单元测试共同覆盖以下内容：

| 覆盖 | 测试入口 |
|---|---|
| 全部错误的实际 HTTP 状态、安全响应、429 头 | `TestDocumentErrorMappingAndSafeMessages`、`TestTikaErrorMapping` |
| 原始体/文件/解码后 Base64 上限 | `TestDocumentSizeLimitsAndCleanup`、`TestDocumentUnknownLengthMultipartRawLimit`、`TestTikaInputErrorsAndLimits` |
| PDF 像素、页数、临时空间，失败后清理/名额恢复 | `TestResourceBothRoutesPDFLimits` |
| 慢上传真正解除 socket 阻塞 | `TestDocumentSlowTCPUploadDeadline`、`TestTikaSlowTCPUploadDeadline` |
| 真实 TCP 断开/期限，渲染/推理两个阶段，取消后无下一页 | `TestResourceBothRoutesDisconnectAndDeadlineStopPDF` |
| 阻塞原生工作保持名额，忙碌时旧 OCR、health/version 响应 | 同上，共两入口乘两阶段乘两触发方式 8 个组合 |
| 子进程挂起/输出超限/进程树终止和回收 | `TestPopplerProcessFailuresAndBounds`、`TestPopplerCancellationReapsTree` |
| 任务 ID、已知页数、格式、耗时和日志隐私 | `TestResourceTaskLogsAndPrivacy`、`TestResourceParserAndPanicLogsAreSafe` |
| 图片组装时取消 | `TestResourceImageAssemblyObservesCancellation` |

新增日志/图片取消测试先实际失败，再实现修复；跨入口资源矩阵用于回归验证原有保障，没有将这些既有行为冒充为新修复。

进程级环境和复验命令：

```powershell
$env:GOTOOLCHAIN = 'auto'
$env:GOSUMDB = 'sum.golang.org'
$env:CGO_ENABLED = '1'
$env:GOFLAGS = '-buildvcs=false -ldflags=-linkmode=internal'
$env:GIN_MODE = 'release'
Remove-Item Env:OCR_VALIDATION_REPORT, Env:OCR_PDF_VALIDATION_REPORT -ErrorAction SilentlyContinue
go test ./... -count=1
go vet ./...
go test -tags document_integration ./internal/... -count=1
go test ./internal/http/handler -run 'TestResource|TestDocumentSlowTCPUploadDeadline|TestTikaSlowTCPUploadDeadline' -count=10
python -B -m unittest discover -s scripts/documentcheck -p 'test_*.py'
python -B scripts/documentcheck/endurance.py
```

本机 race 使用已安装 GCC 15.2 的外部链接，只改变当前进程环境：

```powershell
$env:CC = 'C:/msys64/mingw64/bin/gcc.exe'
$env:PATH = 'C:\msys64\mingw64\bin;' + $env:PATH
$env:GOFLAGS = '-buildvcs=false'
go test -race -tags document_integration ./internal/... -count=1
```

真实资源缺失必须失败，不跳过后写成通过；上述命令不刷新前序质量报告。实际执行结果与本机资源记录见 [OCR-006 工单](../issues/OCR-006-resource-controls.md) 和 [耐久报告](deeptutor-ocr-resource-endurance.json)。

## 耐久测量方法

开发脚本 `scripts/documentcheck/endurance.py` 使用真实服务、模型及固定 PDF 工具，仅以 Python 标准库驱动 HTTP 和 Windows 计数器；它不是生产推理依赖。7 种输入为 PNG、JPEG、原生 PDF、扫描 PDF、同页混合、跨页混合、含空白中间页 PDF。两轮共 14 次预热，随后恰好 50 份连续测量文档，交替调用 JSON/Tika，无客户端重试，不主动 GC 或修剪工作集。

脚本记录每份文档的延迟、响应校验、私有内存、工作集、峰值、句柄、已观察的自有子进程和临时残留；比较首末各 10 份的中位数以及 5 批趋势。私有内存允许预热后的分配器缓存平台，但持续增长需调查，不能只看进程未崩溃。判定阈值在脚本中预先声明并用合成指标单测，报告同时保留原始样本，便于复核而不是只输出布尔值。

Windows `PrivateUsage`/工作集和句柄是进程层指标；句柄数不是每个 ORT 张量/会话的专用计数。100ms 抽样可能漏掉短命子进程，采样到的进程族峰值只是下界；OS 生命周期峰值与抽样峰值分别记录。每次请求后的闲置检查和最终检查均要求文档子进程/临时目录无残留。

本机隐藏控制台程序启动时会带一个持续存在的 `System32/conhost.exe`。只把首次预热前、路径已验证的该进程实例作为控制台基线单列，保留 PID 和创建时间及所有未过滤的子进程样本。后来启动的同名进程、路径不符或 PID 被复用的实例都不是例外，PDF 工具及其控制台也不能作为基线排除。自有服务停止后，再以保留的进程句柄验证全部已观察后代（包括启动控制台）退出，不通过杀掉无关进程来通过检查。

测量时复现 Windows 进程退出窗口：`QueryFullProcessImageNameW` 已返回 WinError 5，但同一个保留句柄的即时等待仍显示运行，随后 50ms 内才变为已退出。独立 120 次短进程终止试验均复现该查询失败，其中 119 次即时句柄尚未退出。采样器只对这类失败作有界、同句柄退出确认，并记录诊断事件；已退出实例的路径保持未知，不能作为控制台基线。持续存活且无法读取信息的进程仍使测量失败，不把所有“拒绝访问”都当作退出，也不重试文档请求。

已发现历史资源目录清单字段不一致：`resources.json` 的 `inventory_sha256` 指向旧清单哈希，而当前已提交的 `poppler-distribution.json` 实际 SHA-256 为 `a97c3eabc33d3f0e5f0f9524748a633bd57d840434cf556a3221ae8eb6751057`。本单不重写历史清单或报告；测量脚本显式固定这一个已核对的清单哈希，逐个校验其列出的已安装文件，并独立校验四个工具的固定哈希。不允许任意清单漂移通过；发布清单统一留给 OCR-007。

## 本机最终结果

2026-12-08 最终实际执行退出 0，`all_passed=true`；14 次预热后 50/50 文档、78 页通过，JSON/Tika 各 25 次。源码、脚本和资源前后哈希一致，文档请求不重试。主机为 Windows 10 x64 19044、i5-1135G7、8 逻辑 CPU、约 31.67 GiB 系统物理总量。

| 指标 | 实测 |
|---|---|
| 首末各 10 文档私有内存中位数 | 190.535 -> 184.223 MiB |
| 50 文档期间采样私有峰值 | 495.984 MiB |
| 进程生命周期提交峰值（含预热） | 496.008 MiB |
| 首末批句柄中位数 | 235 -> 237 |
| 5 批句柄中位数 | 235 / 237 / 237 / 237 / 237 |
| 整文档 HTTP p50 / p95 | 1781.5 / 2484 ms |
| 采样点 / 采样错误 | 1083 / 0 |
| 闲置 PDF/非基线后代及临时残留 | 0 |
| 服务停止后全部已观察后代 | 已退出，包括启动控制台 |

普通全量测试、vet、真实模型完整集成、带真实模型的完整 race 均退出 0；关键异常子集重复 10 次通过，开发 Python 全套 52 项（本单新增 23 项）通过。详细命令、环境及 RED/GREEN 记录见 [工单](../issues/OCR-006-resource-controls.md)。

**不能只读最后一次绿色结果：** 早期一轮句柄首末批为 223 -> 239（+16），超过固定 +8 门槛而失败。历史批中位数 223/235/239/239/239 以及原失败结论完整保留在报告中；没有改阈值。后段平台和最终测量的 235/237/237/237/237 支持本机窗口内未观察到持续增长，但 +16 的句柄类型/机制没有归因。当前最终闲置句柄也未全部回到预热后 229 的基线。这里接受的是人工复核后的**有界筛查**，不是宣称旧失败消失或某个句柄泄漏已经修复；若再触发，需在同一个存活进程上补做前后句柄类型快照。

这是一轮开发主机上的有界泄漏筛查，不能证明不存在低于阈值的小泄漏，也不是长期运行、吞吐或 N150 性能承诺。
