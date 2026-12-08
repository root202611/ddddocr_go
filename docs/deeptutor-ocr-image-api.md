# OCR-002 图片多行中英文接口

日期：2026-12-07。范围：PNG/JPEG 图片 JSON 接口；不包含 PDF、Tika 接口或 NAS 联调。

阶段更新（2026-12-08）：OCR-002 已审核并以 `37d0302` 提交远程 main；OCR-003 新增的版本与 Tika 图片接口见 [独立说明](deeptutor-ocr-tika-image-api.md)。本页原有质量数据与进程报告是 OCR-002 阶段快照，不能把当时未注册 `/version`、`/tika` 的状态当成当前路由状态。

OCR-004 起启用文档还必须配置固定 PDF 后端；OCR-005 已支持原生、扫描、混合及 force PDF，见 [最新 PDF 说明](deeptutor-ocr-scanned-pdf-api.md)。本页原有图片配置和成功结构保持有效，早期 PDF 415/422 的阶段快照不代表当前全部 PDF 行为。

## 启用与运行

默认 `OCR_DOCUMENT_ENABLED=false`，旧验证码/滑块/健康接口可照常运行，新 `/ocr/document` 返回 503。启用后模型、字典或配置错误也只令新接口不可用，详细原因写启动日志，不会因为缺少新模型而终止旧服务。

先按 [OCR-001 工具说明](../scripts/documentcheck/README.md) 准备固定模型。在项目根目录的 PowerShell 执行：

```powershell
$env:GOTOOLCHAIN = 'auto'
$env:GOSUMDB = 'sum.golang.org'
$env:CGO_ENABLED = '1'
$env:GOFLAGS = '-buildvcs=false -ldflags=-linkmode=internal'
$env:OCR_DOCUMENT_ENABLED = 'true'
$env:OCR_DET_MODEL_PATH = (Resolve-Path 'models/document/ch_PP-OCRv5_mobile_det.onnx').Path
$env:OCR_REC_MODEL_PATH = (Resolve-Path 'models/document/ch_PP-OCRv5_rec_mobile_infer.onnx').Path
$env:OCR_KEYS_PATH = (Resolve-Path 'models/document/ppocrv5_dict.txt').Path
$env:OCR_PDF_BACKEND_PATH = (Resolve-Path 'tools/poppler').Path
go run ./cmd/server
```

变量仅影响当前 PowerShell 会话。模型路径必须显式提供，构造器检查 OCR-001 固定的 SHA-256、配套字典与模型元数据，不能混用 OCRv4 字典。OCR-002 当时不要求 PDF 工具；从 OCR-004 起，共享文档就绪条件包含固定 PDF 后端，但仍无服务端 Python/OpenCV 依赖。

原 `build.bat` 尚未升级为包含文档模型的分发包；该工作留给 OCR-007。当前可开发运行，但不要把旧四文件 release 包当作已包含新模型。

## 请求与响应

上传文件：

```powershell
curl.exe -sS 'http://127.0.0.1:8000/ocr/document' -F 'file=@testdata/document/images/mixed.png' -F 'return_boxes=true'
```

或者发送表单字段 `image`（标准 Base64，可带 data URL 前缀），支持 multipart 或 application/x-www-form-urlencoded；JSON 请求体不支持。文件/图片字段只允许二选一，重复参数、空输入、非法 Base64 返回 400。图片魔数而非扩展名决定类型，PNG/JPEG 损坏返回 422；PDF、GIF 等格式返回 415。

可选项：`return_boxes=true|false`，默认 false；`max_pages` 是不超过服务上限的正整数，当前图片固定一页；`ocr_mode=auto|force`，图片流程相同，为未来 PDF 保留。参数省略使用默认值，显式传 0 或未知值不会被当作“不限”。

返回 `{code:200,message:"Success",data:{text,markdown,page_count,elapsed_ms,pages}}`，完整字段见 [接口规格](deeptutor-ocr-spec.md#32-post-ocrdocument)。始终返回逐行文字及真实 CTC 分数；`return_boxes=false` 只省略每行 box，不省略 lines。坐标是 EXIF 校正后的原图像素四边形（TL/TR/BR/BL），宽高属于同一空间，透明背景先合成白色。

真正空白图片成功返回空文字和空 lines；非空图片无检测/识别文字返回 422，不能把识别失败当空白。Markdown 统一添加 Page 1 标题，保留行序，按几何间距/缩进插入段间空行，并转义用户文字中的 Markdown 控制符。

## 资源与错误

新接口的预算从接受任务时起算，包括上传、解码、预处理和推理。默认单任务无排队，满额立即 429、带 `Retry-After: 1`。原 HTTP 接口不套用这些新限制。

| 环境变量 | 默认值 | 可配置范围 |
|---|---:|---|
| OCR_MAX_FILE_BYTES | 33554432 | 正整数，不超过 32 MiB |
| OCR_MAX_REQUEST_BYTES | 50331648 | 正整数，不超过 48 MiB，且至少覆盖文件上限 |
| OCR_MAX_IMAGE_PIXELS | 25000000 | 正整数，不超过 2500 万 |
| OCR_MAX_PAGES | 20 | 1 至 20；本阶段仅一页图片 |
| OCR_DOCUMENT_CONCURRENCY | 1 | 1 至 4；仍不设置任务等待队列 |
| OCR_DOCUMENT_TIMEOUT_SECONDS | 240 | 1 至 240 秒 |

单个输入/输出 float32 张量还有 32M 元素（128 MiB）上限。短边放大后的检测尺寸与识别批输出在分配前检查；原图小于像素上限也可能因检测张量过大或长宽比极端而返回 413。并发上调会增加内存消耗，本次性能证据以默认并发 1 为准。

错误使用真实 HTTP 状态和 `{code:状态,message:简短信息,data:null}`：400 参数、413 大小/像素/张量限制、415 类型、422 损坏/识别失败、429 忙碌、503 未启用/依赖失败、504 预算到期、500 未预期错误。若客户端请求已取消但连接仍可写，返回标准 408；已断开则客户端可能收不到响应。所有错误均不把本地模型路径、内部栈或上传正文写入响应。

慢上传通过真实连接读取期限中断；取消还传给解码、图像/几何循环及 ONNX Runtime RunOptions。即使下层暂未结束，任务也不在后台脱离后提前释放并发名额。关闭环境前先停止接收新任务、等待任务结束，再关闭新旧模型会话，最后销毁唯一 ORT 环境。

推理完成后先停止上传取消回调、恢复读期限并释放计算名额，再发送响应；慢客户端不能借响应传输占住 OCR 并发槽。新接口成功响应写入另有 10 秒期限，错误响应为 1 秒，并在期限内刷新 HTTP 缓冲；这些期限不应用到旧接口。

提前拒绝上传时，先以确定的 Content-Length 发送并刷新错误响应，再最多花 1 秒排空不超过 48 MiB 的剩余请求，随后关闭连接。这样既避免慢上传阻塞 429/503，又给正常的先上传再读响应客户端完成发送的机会；不能指望服务无限等待被拒绝的上传。

## 实现与验证

服务端完全使用 Go + ONNX Runtime，不调用 OCR-001 的 Python 参考流程。检测采用连通区域、凸包、旋转最小外接框、评分与扩张；裁剪使用三次插值透视变换，缩放采用双线性插值，识别按批解码 CTC 并保留英文空格。浮点/边界舍入可与 Python/OpenCV 不完全一致；检测仅处理外部轮廓，不把孔洞及其嵌套岛作为额外文字框，不能声称逐位复现 RETR_LIST。

合并框的外接矩形可能略越出原图，裁剪保留该几何并按 BORDER_REPLICATE 采样，允许的越界幅度不超过原图对角线，仍检查退化/非有限坐标及分配上限。对外坐标再裁到原图范围，`return_boxes` 不改变裁剪与识别结果。

原生 Go 固定图片集见 [机器验证结果](deeptutor-ocr-image-api-validation.json)：11 张图片，965 个参考字符、10 次编辑，总体 CER 1.0363%，最差页面 6.6667%，行序全部通过。该值与 OCR-001 的 18 个图/PDF 案例 CER 不属于同一统计总体，不能直接当成性能或质量回归百分比。其余标点/空格差异保留在机器结果中，未通过删空格或改参考答案掩盖。

在设置好 Go 环境后，分别运行：

```powershell
go test ./... -count=1
go vet ./...
$env:OCR_VALIDATION_REPORT = (Join-Path (Get-Location) 'docs/deeptutor-ocr-image-api-validation.json')
go test -tags document_integration ./internal/... -count=1
```

无 tag 的测试不依赖真实模型，覆盖 EXIF 1 至 8、透明背景、尺寸/退化变换、错误状态、原契约、忙碌、慢上传、取消和关闭顺序。带 tag 的真实模型验证依赖项目根目录 ORT DLL、旧模型与新配套模型，缺失则明确失败，不跳过。它还验证真实 HTTP 文件/Base64 一致、原生推理中断后可复用会话、关闭新模型不影响旧模型。

本机并发检测使用较新的 MinGW GCC 15.2（仅当前命令环境）：

```powershell
$env:CC = 'C:/msys64/mingw64/bin/gcc.exe'
$env:PATH = 'C:\msys64\mingw64\bin;' + $env:PATH
$env:GOFLAGS = '-buildvcs=false'
go test -race ./internal/... -count=1
go test -race -tags document_integration ./internal/... -count=1
```

系统默认的旧 GCC 8 配置无法启动 race 可执行文件（0xc0000139），切换已有 GCC 15.2 后普通及真实模型 native race 测试均通过；未修改全局编译器配置。实际目标 Windows、真实教材、50 文档稳定性及 NAS 知识库验收仍由后续工单完成。

完整 Gin 进程的默认禁用、坏模型和正常启用三种配置，及实际并发 200/429 行为可使用 `python scripts/documentcheck/smoke_image_api.py` 重现，证据见 [进程联调记录](deeptutor-ocr-image-api-smoke.json)。脚本仅是开发验证驱动，在系统临时盘编译并清理自己的服务进程，不是服务端 Python 依赖。

最终原脚本连续三次运行全部通过。完整测试命令、回归问题与阶段限制同时记录在 [OCR-002 工单](../issues/OCR-002-image-document-api.md)。
