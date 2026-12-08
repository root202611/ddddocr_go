# OCR-005 扫描与混合 PDF

日期：2026-12-08。范围：单栏横排印刷体中英文 PDF 的原生文字、扫描页、文字与栅格图混合页。复用现有 JSON/Tika 入口及 PP-OCRv5 模型，不新增上传接口或模型环境。

## 启用与调用

继续使用 [OCR-004 的 PDF 配置](deeptutor-ocr-native-pdf-api.md#配置与启动)。默认关闭，启用文档时仍需三份配套 OCR 资源和固定 Poppler 后端；不增加 Python/OpenCV 服务运行依赖。

```powershell
$env:OCR_DOCUMENT_ENABLED = 'true'
$env:OCR_DET_MODEL_PATH = (Resolve-Path 'models/document/ch_PP-OCRv5_mobile_det.onnx').Path
$env:OCR_REC_MODEL_PATH = (Resolve-Path 'models/document/ch_PP-OCRv5_rec_mobile_infer.onnx').Path
$env:OCR_KEYS_PATH = (Resolve-Path 'models/document/ppocrv5_dict.txt').Path
$env:OCR_PDF_BACKEND_PATH = (Resolve-Path 'tools/poppler').Path
$env:OCR_PDF_DPI = '200'
$env:OCR_PDF_MODE = 'auto'
go run ./cmd/server
```

Go 工具链、CGO 和本机 ORT DLL 的进程级设置见 [图片启动说明](deeptutor-ocr-image-api.md#启用与运行)。原 `build.bat` 尚未升级为完整分发包，不能据此宣称干净 Win10 已验收。

JSON 文件上传：

```powershell
curl.exe -i 'http://127.0.0.1:8000/ocr/document' `
  -F 'file=@testdata/document/pdfs/same_page_mixed.pdf' `
  -F 'ocr_mode=auto' -F 'return_boxes=true' -F 'max_pages=20'
```

Tika 原始字节上传：

```powershell
curl.exe -i -X PUT 'http://127.0.0.1:8000/tika' `
  -H 'Content-Type: application/octet-stream' `
  -H "Content-Disposition: attachment; filename*=UTF-8''%E6%B7%B7%E5%90%88.pdf" `
  --data-binary '@testdata/document/pdfs/same_page_mixed.pdf'
```

PDF 仍通过 JSON multipart `file` 或 Tika 原始字节提交，`image` Base64 字段只限 PNG/JPEG，PDF 走该字段为 415。中文或缺文件名均按魔数识别，文件名不参与临时路径。

## 逐页策略

| 模式/页面 | 唯一文字来源 |
|---|---|
| auto：有效文字层且无栅格图 | 原生抽字，method=text_layer |
| auto：含栅格图、mask/smask，包括有有效文字层的混合页 | 整页渲染后 OCR，method=ocr |
| auto：文字层为空、无效 UTF-8、替换字符、私用区或异常控制字符 | 丢弃该页不可用文字层，整页渲染并验证空白/OCR |
| force：任意 PDF 页面 | 跳过抽字，整页渲染并验证空白/OCR |
| 任意模式：渲染确认真正空白 | 保留页号、空 text、空 lines，method=text_layer，不伪造识别结果 |

同页的原生文字和扫描图一起渲染，**不能把原生抽字再拼到 OCR 结果里**。带装饰位图的文字页也保守选择整页 OCR，可能增加耗时，但不把图中的正文静默漏掉。

仅文字层编码/质量不可用允许回退。损坏 PDF、Poppler 致命语法诊断、加密、工具失败、超限或取消不能被“试一下 OCR”掩盖。Poppler 即使退出码 0，只要报告已识别的致命 Syntax Error 仍整份 422。

JSON 的 `ocr_mode` 省略时固定 auto，可显式 auto/force；Tika 使用服务端 `OCR_PDF_MODE`，不读取额外表单或查询参数。该配置仅影响 PDF，PNG/JPEG 流程不变。force 不是另一个识别模型，不保证一定比原生文字层更准确。

## 结果与边界

JSON 结构不变，Tika 成功返回与 JSON `data.markdown` 逐字相同的 UTF-8 Markdown，无 JSON/BOM。每页及行顺序就是输出顺序，Markdown 保留 `## Page N`、段落及英文空格，并转义原始控制符。

- 原生文字页：score=null；`return_boxes=true` 时 box=null，false 时省略 box。
- OCR 页：逐行保留真实 CTC 分数，坐标是配置 DPI 下、旋转/CropBox 后的**实际渲染像素**，不是 PDF 点单位；四点顺序 TL/TR/BR/BL，width/height 与坐标一致。
- `return_boxes=false` 只影响坐标序列化，不改变文字、分数、行序或段落。OCR 段落使用与图片接口一致的几何规则，不因隐藏坐标而丢掉段间空行。
- 真正空白不表示文件结束；后续页继续处理。非空页面未检测/识别出有效文字，或仅识别出空格，整份 422，不假作空白成功。
- 任意页失败则整份非 2xx；JSON data=null，Tika 为安全简短纯文本，不输出已经解析的前几页。

此前的文件/请求、20 页、2500 万像素、240 秒总预算、默认单任务无排队、32 MiB 文档文字/100000 行及临时文件限制继续生效。页数超过请求收紧值返回 413，不截断文档；参数 0 或超过服务端配置则为 400。

抽字预算包括最终丢弃的坏文字层；即使 UTF-8 解码失败，也累计原始字节和行数，在回退 OCR 前检查整份 32 MiB/100000 行。最终输出文字与行数另外累计，不能借多次回退或混合来源绕过限制。

每份文档共用一个任务名额，JSON/Tika 互相可触发 429/Retry-After。逐页处理仅保留当前页栅格，PNG 在解码后、OCR 前移除；返回结果不持有该页像素。取消后不再启动剩余页，正在运行的子进程/原生模型返回前不会提前释放名额。固定 PDF 工具的隐藏 Job 进程树终止、等待及目录清理沿用 OCR-004。

临时预算仍为单请求输入加当前 PNG 的应用层限制，并非 OS 磁盘硬配额；不承诺进程内部内存硬隔离或已通过 50 文档耐久。可分发包、目标机及 NAS 联调继续由 OCR-006 至 OCR-008 验收。

## 质量与重复验证

真实 Go + ORT + Poppler 固定样例的结果见 [质量报告](deeptutor-ocr-scanned-pdf-validation.json)。auto 和 force 分开统计，各 9 页、762 参考字符、2 次编辑，CER 0.2625%，最差页面 1.3793%，顺序全部通过。保留英文空格、标点和大小写，仅按既定规则作 NFC/换行规范化；不修改参考样例或放宽门槛。该统计只属于这组 PDF，不能与图片集或历史 Python 图/PDF 混合集直接比较百分比。

在设置好 Go 环境后执行：

```powershell
go test ./... -count=1
go vet ./...
$env:OCR_PDF_VALIDATION_REPORT = (Join-Path (Get-Location) 'docs/deeptutor-ocr-scanned-pdf-validation.json')
go test -tags document_integration ./internal/... -count=1
Remove-Item Env:OCR_PDF_VALIDATION_REPORT -ErrorAction SilentlyContinue
go test -race -tags document_integration ./internal/... -count=1
python -B scripts/documentcheck/smoke_scanned_pdf.py
```

本机 race 使用已有 GCC 15.2 外部链接的进程级设置，见 [图片验证说明](deeptutor-ocr-image-api.md#实现与验证)，不修改全局工具链。真实资源缺失必须失败，不能跳过后宣称集成通过。

独立真实模型记录验证文本、分数、四点框来自同一次实际推理，并与独立 Poppler 渲染尺寸对照；还验证关闭新模型不影响旧验证码 MtJe。完整进程的默认禁用、坏后端、启用及全局 force 行为、两个入口和共享并发见 [进程报告](deeptutor-ocr-scanned-pdf-smoke.json)。开发 Python 脚本仅驱动本机 HTTP，不是推理实现。

测试和剩余范围写入 [OCR-005 工单](../issues/OCR-005-scanned-mixed-pdf.md)。本阶段只覆盖获授权的固定合成资料，不宣称手写、双栏、公式/表格结构、真实教材、另一台干净 Win10 或 NAS 知识库已验收。
