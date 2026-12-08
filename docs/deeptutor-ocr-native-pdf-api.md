# OCR-004 原生文字 PDF 接口

日期：2026-12-08。范围：有效文字层、无栅格图的单栏 PDF，支持多页及真正空白页。JSON 与 Tika 共用解析流程；扫描 PDF、文字与栅格图混合页、强制 OCR 留给 OCR-005，本阶段整份返回 422，不交付部分页。

阶段更新：本页为已审核并以 `37beb0c` 提交的 OCR-004 说明，424 项报告保留为当时快照。OCR-005 已实现扫描、混合和 force PDF，详见 [后续接口说明](deeptutor-ocr-scanned-pdf-api.md)；下文阶段性的扫描/force 422 不是当前行为。加密、损坏及不可识别的非空页仍整份失败。

## 配置与启动

先按 [固定资源准备说明](../scripts/documentcheck/README.md) 准备 OCR 模型和 Poppler Windows **26.09.0-0**。保留完整 `tools/poppler/Library` 及相邻 `share` 布局，不是只复制四个 EXE。工具来源、哈希与再分发注意事项见 [PDF 后端证据](deeptutor-ocr-pdf-backend.md)。本阶段不修改 release 打包，跨机分发仍由 OCR-007 验证。

在已有 [图片接口环境配置](deeptutor-ocr-image-api.md#启用与运行) 基础上增加：

```powershell
$env:OCR_PDF_BACKEND_PATH = (Resolve-Path 'tools/poppler').Path
$env:OCR_PDF_DPI = '200'
$env:OCR_PDF_MODE = 'auto'
$env:OCR_MAX_TEMP_BYTES = '268435456'
go run ./cmd/server
```

`OCR_PDF_BACKEND_PATH` 现在是启用文档功能的必填项，可指向发行根目录、`Library` 或 `Library/bin`。启动检查四个固定工具的 SHA-256 和真实 `-v` 输出；缺件、错误版本/哈希或无法加载 DLL 均使文档接口和 `/version` 返回 503，原验证码、滑块和健康接口照常运行。默认 `OCR_DOCUMENT_ENABLED=false` 不变。

启动日志包含配置的后端路径及内部原因链，HTTP 响应不泄露这些信息。运行期间发生 PDF 依赖不可用也会撤销文档就绪状态，修复后需重启；普通请求损坏、取消、超时和超限不撤销就绪状态。

| 配置 | 默认值与范围 |
|---|---|
| `OCR_PDF_BACKEND_PATH` | 启用文档时必填，不自动搜索 PATH 或切换后端 |
| `OCR_PDF_DPI` | 200；100 至 300，控制页尺寸像素空间及空白验证渲染 |
| `OCR_PDF_MODE` | auto 或 force；Tika 的默认模式，本阶段 force PDF 返回 422 |
| `OCR_MAX_TEMP_BYTES` | 256 MiB，可收紧为正整数；包含输入 PDF 与当前渲染文件 |

32 MiB 文件、48 MiB 请求、2500 万页像素、20 页、240 秒总预算及默认单任务无队列仍生效。`max_pages` 只能收紧，不截取前若干页伪装整份成功。

## JSON 文件上传

```powershell
curl.exe -i 'http://127.0.0.1:8000/ocr/document' `
  -F 'file=@testdata/document/pdfs/native_text.pdf' `
  -F 'return_boxes=true' -F 'max_pages=20' -F 'ocr_mode=auto'
```

PDF 通过 multipart `file` 提交；`image` Base64 字段仍仅限图片，塞入 PDF 返回 415。文件名不决定格式，且不参与私有临时路径生成。

成功仍使用 `{code:200,message:"Success",data:{text,markdown,page_count,elapsed_ms,pages}}`。每页 `method=text_layer`，`width/height` 由 CropBox 点尺寸、旋转和配置 DPI 计算；当前没有文字层定位，行 `score=null`，`return_boxes=true` 时 `box=null`，false 时省略 box。不伪造置信度或整页框。

保留原生中文、英文空格、页内换行和段间空行，按原生内容流顺序输出，不宣称恢复多栏阅读顺序。Poppler 使用 `-raw -enc UTF-8 -eol unix`，后端移除终结 form-feed；服务再去掉一枚页结束 LF，其余行内空格和段落不压缩。全文页间使用空行，Markdown 按 `## Page N` 分页并转义文字中的控制符。

## Tika 原始字节上传

```powershell
curl.exe -i -X PUT 'http://127.0.0.1:8000/tika' `
  -H 'Content-Type: application/octet-stream' `
  -H "Content-Disposition: attachment; filename*=UTF-8''%E5%8E%9F%E7%94%9F.pdf" `
  --data-binary '@testdata/document/pdfs/native_text.pdf'
```

响应是与 JSON `data.markdown` 逐字相同的 `text/markdown; charset=utf-8`，无 JSON/BOM。中文文件名与无文件名均可；MIME 元数据不改变魔数检测。`GET /version` 仍返回协议标识 `4.0.0-ocr-api`，不是完整 Apache Tika 支持声明。

JSON 未指定 `ocr_mode` 时默认 auto；Tika 沿用 `OCR_PDF_MODE`。本阶段任一入口选择 force 都不能完成 PDF OCR，因此返回 422。图片识别不受该模式影响。

## 整份成功与失败

先检查加密、页数、所有页面尺寸和栅格信息，再逐页抽字。以下情况拒绝整份，JSON 的 data 为 null，Tika 返回简短纯文本，不输出前面已经提取的页面：

- 任意页含栅格图、图像 mask 或 smask，包括文字层有效但带装饰位图的页面：422。
- 文字层含无效 UTF-8、替换字符、私用区或异常控制字符，或没有可用文字：需要 OCR 时 422。
- 空文本页会按配置 DPI 渲染并检测是否真正空白；空白保留原页号、空 text、空 lines。非空矢量/轮廓文字不能误作空白，返回 422。
- 所有加密 PDF 都是 422，包括空用户密码仍可打开的 PDF；损坏内容不能因为抽到一个文字前缀就算成功。
- 超过请求/文件、页数、预计/实际渲染像素或临时空间：413。超时 504，已取消且仍可写 408，工具不可用 503，其余未预期内部错误 500。

临时文件使用独立随机目录和固定 `input.pdf`，成功、失败、取消均清理。子进程不经过 shell、禁用 stdin，在 Windows 隐藏启动，并使用 Job 管理进程树；取消后先终止并等待子进程退出，再清理目录和释放文档名额。

额外输出保护：每次工具调用最多 30 秒且受剩余任务预算约束，stdout/stderr 各最多 32 MiB；文档原生文字总量最多 32 MiB、总行数最多 100000，超过返回 413。单次空白验证 PNG 最多 128 MiB，且受剩余临时预算约束；尺寸在解码前复查。

渲染文件增长按 25 毫秒轮询并在进程退出后复查，这是应用层限制，不是 OS 磁盘硬配额，瞬时写入可能越过阈值后才被终止。Job 用于进程树生命周期管理，不把它宣称为完整内存/磁盘隔离；资源耐久和目标机验证留给 OCR-006 至 OCR-008。

## 验证

设置前述 Go 环境后分别执行：

```powershell
go test ./... -count=1
go vet ./...
go test -tags document_integration ./internal/... -count=1
go test -tags document_integration ./internal/document -run 'TestNativePDF|TestPopplerRealFixtures' -count=1
go test -race -tags document_integration ./internal/... -count=1
python -B scripts/documentcheck/smoke_native_pdf.py
```

本机 race 使用已有 GCC 15.2 及进程级环境设置，见 [图片验证说明](deeptutor-ocr-image-api.md#实现与验证)，不修改全局配置。

默认单测使用可控 PDF 后端/工具子进程，覆盖命令参数、限额、取消、进程树回收、就绪与清理；带 tag 的 Go 集成使用真实固定 Poppler，缺工具明确失败，不跳过。固定样例保持原 SHA-256；原始带空白页 PDF 后面仍有扫描页，因此本阶段必须整份 422，另用内存生成的原生三页样例验证空白中间页可保留。

完整服务实际请求、逐页结果和清理证据见 [进程报告](deeptutor-ocr-native-pdf-smoke.json)，命令结果见 [OCR-004 工单](../issues/OCR-004-native-pdf.md)。Python 仅为开发验证驱动，不是服务端运行依赖；不因本机原生抽字成功宣称扫描 OCR、真实教材、另一台干净 Win10、50 文档稳定性或 NAS 知识库验收已完成。
