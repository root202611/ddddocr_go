# DeepTutor 多行中英文 OCR 需求与接口规格

日期：2026-12-07，更新：2026-12-08。状态：OCR-001 至 OCR-006 已完成本机功能与有界资源筛查；OCR-007 已交付本机内部技术包，干净目标机/缺 VC 和 NAS 验收未完成。历史句柄告警及分发边界仍保留披露。

需求工单：[OCR-000](../issues/OCR-000-deeptutor-ocr.md)。实施计划：[计划](deeptutor-ocr-implementation-plan.md)。

## 1. 目标与现状

使 NAS 上的 DeepTutor 能调用 Windows 上的本项目，提取图片、扫描 PDF 和文字 PDF 的单栏中英文内容，输出可进入知识库的 Markdown；保留既有验证码和滑块接口。

旧 `/ocr` 默认模型仍是 `common_old.onnx`，字符表是 `common_old.charset.json`；其识别流程直接缩放整图并解码一个字符序列，不用于文档检测、分行或 PDF 解析。新增图片流程使用独立的 PP-OCRv5 mobile 检测/识别会话，详见 [图片文档接口](deeptutor-ocr-image-api.md)。目录中的 `common_det.onnx` 不作为新检测模型。当前 Windows 运行包曾出现 ONNX Runtime DLL 初始化失败，跨机器部署必须单独验证。

## 2. 首期范围

| 项目 | 首期约定 |
|---|---|
| 图片 | PNG、JPEG；正确处理透明背景、JPEG EXIF 方向 |
| PDF | 原生文字、扫描页、文字与栅格图混合页；按页输出 |
| 文字 | 清晰的横排印刷体中文、英文、数字、常用标点 |
| 排版 | 单栏，支持轻微倾斜文字框的透视裁剪；整页横置、倒置不作准确率承诺 |
| 输出 | 全文、逐页逐行结果；可选坐标；真实可计算的识别置信度；Markdown |
| 部署 | Windows 10 x64 CPU 上运行 OCR；NAS 容器经内网调用，无需在 NAS 安装 OCR 模型 |
| 兼容 | `/ocr`、`/slide_match`、`/health` 原有请求与响应保持不变 |

不纳入首期：手写、竖排、多栏阅读顺序恢复、公式转 LaTeX、表格结构恢复、图片语义描述、Office/EPUB 解析、异步任务协议和自动结果缓存。遇到复杂页面可以尽力提取文字，但不得宣称已恢复其公式或表格结构。

用户故事：US-01 上传中英文图片获取可检索全文；US-02 导入扫描及混合 PDF 且不漏页；US-03 通过 DeepTutor 的 Tika 配置直接使用；US-04 旧调用方不受影响；US-05 在资源受限和失败场景下明确失败，不把残缺文档当成功结果。

## 3. 接口契约

### 3.1 既有接口

`POST /ocr` 仍使用旧识别模型，成功响应保持 `{"code":200,"message":"Success","data":"识别文本"}`，不新增改变默认行为的 `mode`，不把 `data` 改成对象。`/slide_match` 与 `/health` 不变。

### 3.2 POST /ocr/document

支持 `multipart/form-data` 的 `file`，或者表单字段 `image`（图片 Base64，可带 `data:image/...;base64,` 前缀）；不新增 JSON 请求格式。图片优先使用文件魔数识别类型，PDF 通过 `file` 上传，Base64 字段仅用于图片。两者同时提供返回 400，不能静默选择。

| 参数 | 默认 | 语义 |
|---|---|---|
| `return_boxes` | `false` | 是否返回逐行坐标；逐行文字和分数仍保留 |
| `max_pages` | 服务端上限 | 可省略；显式值必须为正整数且不超过服务端上限，否则 400 |
| `ocr_mode` | `auto` | `auto` 或 `force`，后者强制对 PDF 每页渲染识别 |

中文模型同时处理英文，不暴露尚未实现的 `lang=auto/ch/en` 或多模型切换。图片视为一页。

成功响应示例（`return_boxes=true`）：

```json
{
  "code": 200,
  "message": "Success",
  "data": {
    "text": "第一行中文\nHello world",
    "markdown": "## Page 1\n\n第一行中文\nHello world",
    "page_count": 1,
    "elapsed_ms": 321,
    "pages": [
      {
        "page": 1,
        "width": 1200,
        "height": 1800,
        "method": "ocr",
        "text": "第一行中文\nHello world",
        "lines": [
          {"text": "第一行中文", "box": [[10,20],[210,20],[210,60],[10,60]], "score": 0.98},
          {"text": "Hello world", "box": [[10,80],[240,80],[240,120],[10,120]], "score": 0.97}
        ]
      }
    ]
  }
}
```

`page` 从 1 开始；数组顺序就是阅读顺序。图片坐标采用 EXIF 校正后的原图像素；PDF 坐标采用配置 DPI 下渲染页的像素。四点按左上、右上、右下、左下排列，必须把模型缩放与 padding 坐标映射回去。`width/height` 与坐标使用同一空间。

`method` 为 `ocr` 或 `text_layer`。OCR 行的 `score` 是识别模型解码后有效字符置信度的算术平均值，不混用检测分数，不伪造 1.0；具体模型分数处理由选型报告固定。文字层行 `score=null`，暂不提供文字层定位，`return_boxes=true` 时其 `box=null`。`return_boxes=false` 时所有行省略 `box`。响应中的分数是示例，非测试结论。

`text` 内页间空一行；`markdown` 每页使用 `## Page N`，页内保留行和段落。空白页也保留页号。`elapsed_ms` 从 Handler 接收请求起至结果组装完成测量，不含响应传输。

### 3.3 GET /version

返回 HTTP 200、`text/plain; charset=utf-8` 和 `4.0.0-ocr-api`。它是 DeepTutor Tika 适配协议标识，不是 Apache Tika 产品版本，不代表完整 Tika 格式支持；测试连接通过也不代表 OCR 模型质量验收通过。

文档功能被禁用或其模型/PDF 工具不可用时，`/version` 返回 503，避免误报已准备好；已有 `/health` 仍保持原契约。

### 3.4 PUT /tika

接收原始文件字节，不是 multipart；支持类型与 `/ocr/document` 相同。从 `Content-Disposition` 解析 `filename` / RFC 5987 `filename*`；缺少文件名时仍可凭魔数识别 PDF/图片。文件名只是提示，不可直接作为临时路径，也不能仅凭扩展名执行转换。

成功返回 HTTP 200、`text/markdown; charset=utf-8`，响应体为 Markdown，不包 JSON、不带 BOM。调用同一个文档解析服务；默认 `ocr_mode` 来自服务端配置，DeepTutor 无需发送额外表单字段。首期其他格式全部返回 415，包括 TXT、Office、EPUB，避免暗示完整 Tika 兼容。

失败返回真实非 2xx 状态及简短纯文本；不把错误信息、截断结果、JSON 或栈信息伪装成成功 Markdown。日志记录完整内部原因，响应不暴露本地完整路径。

### 3.5 错误约定

| HTTP 状态 | 场景 |
|---|---|
| 400 | 空请求、参数错误、Base64 非法、同时提交两个输入 |
| 408 | 请求上下文已取消且连接仍可写；已断开的客户端不保证收到响应 |
| 413 | 请求体、解码文件大小、像素数或 PDF 页数超限 |
| 415 | 不支持的文件类型；扩展名不能覆盖魔数判断 |
| 422 | 图片/PDF 损坏、加密 PDF、非空页面无法提取有效文字 |
| 429 | 文档并发名额已满，快速拒绝并返回 `Retry-After` |
| 503 | 文档功能禁用、模型或 PDF 后端不可用 |
| 504 | 服务端处理期限已到；只在连接仍可写时返回 |
| 500 | 未预期的内部错误 |

`/ocr/document` 错误使用 `{code: HTTP状态, message: 简短信息, data: null}`。`/tika` 错误使用纯文本。真正空白页成功返回空文字；非空但无法识别的页面不得假作空白页，空白判断阈值随选型样例固定。任一页失败则整份失败，首期不返回部分成功。客户端断开后取消剩余页与子进程工作，不保证已进入的原生推理能立刻中断。

## 4. 推理、PDF 与模块边界

### 4.1 模型处理

OCR-001 已验证并固定 PaddleOCR/RapidOCR 的 PP-OCRv5 mobile ONNX 检测与中英文识别模型，以及 18383 项配套字典。来源、SHA-256、opset 14、ORT 兼容性和预后处理见 [模型契约](deeptutor-ocr-model-contract.md) 与 [资源清单](../scripts/documentcheck/resources.json)；文件名及体积仅能作线索，不能作为兼容证据。Go 业务实现须复现相同样例结果。

检测输出按实际模型解释；DB 类型通常需概率图阈值化、轮廓提取、框评分、扩张和坐标还原，不能把输出直接当作文字框列表。识别需透视裁剪、按模型要求缩放/归一化、匹配字典和 blank 索引、CTC 解码及真实分数计算。不能套用旧模型固定的 int64 输出缓冲区。

单栏按行聚类后从上到下排序，同一行从左到右；保留英文空格和必要标点。段落判断考虑文字高度、行距、缩进，不能仅把所有近邻框合成一段。Markdown 转义会被误解为标题/列表等结构的原始文字，分页标题由服务统一添加。

### 4.2 PDF 策略

每页检查文字质量和栅格图内容。`auto` 下，仅对文字层有效且没有栅格图内容的页直接抽字；文字缺失、乱码或含栅格图的页面整体渲染 OCR，丢弃该页原抽字结果，避免混合页漏字和重复。首期保守处理，带装饰图的文字页也可能走 OCR。`force` 下全部渲染 OCR。

以 200 DPI 为默认渲染参数，按页渲染、按页释放内存；渲染前检查预计尺寸，子进程输出也必须受内存/磁盘上限约束。先读取页数，超过上限整份拒绝。PDF 工具必须提供逐页抽字、栅格内容检查、页数与尺寸查询、渲染；OCR-001 已固定 Poppler Windows 26.09.0-0 的四个 CLI，参数、依赖、哈希及许可见 [PDF 后端证据](deeptutor-ocr-pdf-backend.md)。不能把 `ledongthuc/pdf`、PDFium 和 Poppler 当作等价替换。

加密 PDF 首期统一返回 422。每个请求有独立临时目录，成功、失败、取消均清理；通过参数数组调用工具，禁止拼接 shell 命令。

### 4.3 资源与生命周期

ONNX Runtime 环境由应用统一初始化一次，先关闭所有模型会话再销毁环境。旧识别模型和文档模型独立会话；`Recognizer.Close()` 不再直接销毁全局环境。文档功能默认禁用（`OCR_DOCUMENT_ENABLED=false`），显式启用且所有依赖就绪后才提供新能力，旧部署不因缺新模型停止服务。启用后初始化失败保留旧服务、记录原因，新接口返回 503；重试加载需重启服务。

文档解析服务独立于旧 `OCRService`，两种新 Handler 共用 `DocumentService`，避免把 PDF/Markdown 逻辑塞进验证码识别器。任务级并发控制不阻塞版本/健康接口；原生推理输入、输出张量不得跨请求共享可变缓冲区。

## 5. 配置与硬上限

以下是首期默认值，不是已实测性能；可在 OCR-001 报告中依据目标机结果下调，变动需同步本规格与测试。初期不得以“0 不限”关闭保护。

| 配置项 | 默认/要求 |
|---|---|
| `OCR_DOCUMENT_ENABLED` | `false`，启用文档能力需显式设置 `true` |
| `OCR_DET_MODEL_PATH` / `OCR_REC_MODEL_PATH` / `OCR_KEYS_PATH` | 启用时必填，必须是选型报告的配套版本 |
| `OCR_PDF_BACKEND_PATH` | 启用时指向验证通过的 PDF 后端或其工具目录 |
| `OCR_PDF_DPI` | `200`，允许范围 100 至 300 |
| `OCR_PDF_MODE` | `auto`，仅允许 `auto` / `force` |
| `OCR_MAX_PAGES` | `20`，请求仅能收紧 |
| `OCR_MAX_FILE_BYTES` | `33554432`，32 MiB，解码后的文件上限 |
| `OCR_MAX_REQUEST_BYTES` | `50331648`，48 MiB，含 Base64 / multipart 开销 |
| `OCR_MAX_IMAGE_PIXELS` | `25000000`，含渲染后单页图片 |
| `OCR_MAX_TEMP_BYTES` | `268435456`，单请求临时文件总量 256 MiB |
| `OCR_DOCUMENT_CONCURRENCY` | `1`，无等待队列，满额立即 429 |
| `OCR_DOCUMENT_TIMEOUT_SECONDS` | `240`，覆盖服务端收取请求、解析和识别 |

阶段约定：OCR-002/003 交付 PNG/JPEG JSON/Tika，OCR-004 接入固定 PDF 后端，启用必填 `OCR_PDF_BACKEND_PATH`。OCR-005 已支持原生、扫描、同页/跨页混合 PDF 及 force 模式；auto 每页选择单一文字来源，force 逐页渲染，真空白保留，非空无有效文字或任一页失败仍整份报错。详见 [最新 PDF 说明](deeptutor-ocr-scanned-pdf-api.md)，完整 DeepTutor 知识库验收尚未完成。

原生文字 PDF 增加输出边界：工具调用最多 30 秒且受剩余任务期限约束，stdout/stderr 各最多 32 MiB，整份抽字最多 32 MiB/100000 行，超限 413；空白验证 PNG 最多 128 MiB 且不超过剩余临时预算。临时文件增长是轮询/退出后检查，不宣称 OS 磁盘硬配额。文字层保留行内空格/段落，仅移除 Poppler 末尾 form-feed 与一枚页结束 LF。

OCR-005 沿用上述边界：全部渲染 PNG（不只空白验证）受剩余临时预算和像素上限约束；抽字累计包含被丢弃层及坏 UTF-8 的原始字节/行数，在回退前检查。最终原生/OCR 混合输出也独立受 32 MiB/100000 行限制，不允许靠回退绕过总量。

图片实现还限制单个 float32 张量为 32M 元素（128 MiB），按最终缩放尺寸及识别输出估算预检；即使原图未超过像素上限，过大检测张量或极端长宽比仍可返回 413。`OCR_DOCUMENT_CONCURRENCY` 可设 1 至 4，不增加等待队列。

只给新上传路由设置请求体大小和读取期限，不能把 `MaxMultipartMemory` 当作上传上限，也不能无意缩短旧接口期限。接收请求时起算期限；慢速上传需实际的读取期限，只有 `context.WithTimeout` 不足以打断阻塞读取。响应开始前确认全文件处理成功；不通过输出占位字节维持连接。240 秒是服务端预算，仍需联调验证代理、客户端网络超时。

## 6. 验收

### 6.1 固定样例与质量

OCR-001 建立带来源说明、预期文字、正确页数及顺序的固定验收集，覆盖至少 10 张图片和 6 份 PDF：中英混排、英文单词空格、轻微倾斜、透明图、EXIF 旋转；PDF 包含原生、扫描、混合、空白页和加密文件。用于故障测试的损坏/加密文件不参与准确率统计。合成样例可先建，发布前补上用户实际教材中获准使用的代表页面。

清晰单栏印刷体样例按 Unicode 字符计算 CER（编辑距离/参考字符数）；将 CRLF 统一为 LF、Unicode NFC 规范化，仅移除排版换行进行文字 CER 统计，保留英文空格、标点和大小写。门槛：整体 CER <= 5%，任一有效页面 CER <= 10%；页面与行顺序通过独立断言验证。不能靠删除英文空格或漏掉难页提高分数。达不到则回到选型/算法工单，不能把连通成功当质量通过。

### 6.2 协议与稳定性

旧接口契约回归；新接口文件/Base64、中文文件名及无文件名通过。两种接口输出来自相同结果。超限、损坏、无文字非空页、取消、忙碌状态均有自动测试；PDF 不漏页、不重复文字、不静默截断。纯逻辑和 HTTP 测试不依赖真实模型；真实推理/PDF 测试使用独立 build tag，发布验证必须执行而非跳过。

并发和取消测试后活动任务、临时目录、子进程、模型句柄恢复稳定。真实模型下连续 50 个固定文档，记录预热后私有内存、峰值内存及首末批基线，调查持续增长；不能仅以运行 10 次未崩溃声称无内存泄漏。记录目标机 CPU、内存、OS、模型版本、每页耗时、整文档 p50/p95 和失败率，不承诺未经实测的 N150 每页 1 至 3 秒。

OCR-006 的本机执行证据、日志隐私策略、Windows 采样边界及历史 +16 句柄告警见 [资源控制与异常验证](deeptutor-ocr-resource-controls.md)。最终 50 文档通过有界筛查，但不将进程句柄计数当作所有原生对象的专用计数，也不将未归因的平台变化写成已修复泄漏；目标机性能与长期观测仍需后续验收。

### 6.3 部署与 DeepTutor

另一台 Win10 x64 机器从完整 release 包启动，验证 ORT 及 VC 运行库、PDF 工具、新模型与字典。打包缺件即失败，不输出成功提示；包含来源、许可证、校验值与配置说明。首期不引入 LibreOffice。

OCR-007 的本机技术交付见 [操作说明](deeptutor-ocr-operations.md) 与 [实际包报告](deeptutor-ocr-release-validation.json)，不视为上述另一台机器已通过。固定 Poppler 的非 ASCII 安装目录需要已有 ASCII 8.3 别名，无可用别名时启动明确失败并要求可写 ASCII 路径；不改变中文上传文件名仅作元数据的协议。对外再分发权利与源码义务另需审查，不把内部构建产物当作合规证明。

记录 NAS 上实际 DeepTutor 版本/镜像标识，对照 v1.7.5 协议测试 `/version` 和 `/tika`；Test 通过后创建新测试知识库，导入图片/扫描/混合 PDF，分别检索中文、英文和跨页内容。不在未确认的实际部署上自动改设置或重建既有知识库。模型或解析规则升级后显式重建测试索引：Tika 解析签名不包含自建模型版本，不能假定客户端缓存自动失效。

## 7. 协议依据与适用范围

此前审阅核对的是官方 v1.7.5 源码，不代表已连接用户 NAS 或完成真实 OCR 测试。Tika 是本次选择的简单接入协议，并非 DeepTutor 唯一远程解析引擎；Docling 同样有远程实现。仅实现下面约定的接口子集，不声称支持所有 Tika 文档格式。

- [Tika 上传、Markdown 落盘和客户端超时](https://github.com/HKUDS/DeepTutor/blob/v1.7.5/deeptutor/services/parsing/engines/tika/remote.py)
- [版本提取与最低兼容版本](https://github.com/HKUDS/DeepTutor/blob/v1.7.5/deeptutor/services/parsing/engines/tika/formats.py)
- [Tika 格式范围和解析缓存签名](https://github.com/HKUDS/DeepTutor/blob/v1.7.5/deeptutor/services/parsing/engines/tika/engine.py)
- [Docling 远程实现](https://github.com/HKUDS/DeepTutor/blob/v1.7.5/deeptutor/services/parsing/engines/docling/remote.py)
