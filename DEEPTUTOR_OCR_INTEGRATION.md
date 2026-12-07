# 让 DeepTutor 调用本 OCR 服务：接口设计与改造建议

> 编写日期：2026-12-07
> 对象：`D:\GoP\ocr_api`（Go + Gin + ONNX Runtime）
> 目标：为 OCR 服务增加**多行中英文识别**，并以 DeepTutor 支持的方式暴露接口
> 结论：**最省事的方式是实现 Apache Tika 4 兼容门面（`GET /version` + `PUT /tika`）**，DeepTutor 选择 `Tika` 解析引擎即可，无需修改 DeepTutor 源码。

---

## 1. 背景与结论

DeepTutor（v1.7.5）的文档解析引擎是**固定白名单**，没有通用的“自定义 OCR HTTP 接口”：

```
text_only / mineru / docling / markitdown / pymupdf4llm / liteparse / tika
```

（源码：`/app/deeptutor/services/parsing/engines/factory.py`）

其中 **Tika 是唯一的“远程 + 简单 HTTP 协议”引擎**，实现成本最低：

- DeepTutor 只会发两个请求：`GET /version` 和 `PUT /tika`；
- `PUT /tika` 的响应体**直接当成 Markdown 写盘**，不解析 JSON；
- 引擎选择 `tika` 后，`needs_local_models=false`，不需要在 NAS 装模型。

因此推荐架构：

```
DeepTutor（NAS 容器）
  └─ PUT http://<OCR服务IP>:8000/tika   （原始文件字节）
       └─ ocr_api：解析文件 -> 多行 OCR -> 返回 Markdown
```

替代方案（不推荐）：

- 修改 DeepTutor 源码新增 `custom_ocr` 引擎：需要改镜像、维护成本高；
- 先用本服务把扫描件转成 `.md`，再手动上传：不是自动化流水线。

---

## 2. DeepTutor 侧的真实协议（已核对源码）

来源：`/app/deeptutor/services/parsing/engines/tika/remote.py`

### 2.1 `GET /version`

- 用于 Settings 里的「Test connection」；
- 返回纯文本，DeepTutor 用正则 `\d+(?:\.\d+)+` 提取版本并校验 `>= 4.0.0`；
- 超时 8 秒。

### 2.2 `PUT /tika`

请求：

```http
PUT /tika HTTP/1.1
Host: <ocr-service>
Content-Type: application/octet-stream
Content-Disposition: attachment; filename*=UTF-8''%E6%89%AB%E6%8F%8F%E4%BB%B6.pdf
Content-Length: <n>

<文件原始字节>
```

- 请求体是**原始文件**，不是 multipart；
- 文件名在 `Content-Disposition` 的 `filename*`（RFC 5987）里；
- 超时 **300 秒**。

响应：

- 必须返回 **Markdown 文本**（`text/markdown; charset=utf-8` 或 `text/plain; charset=utf-8`）；
- DeepTutor 会把响应体写入 `<原文件名>.md`，作为后续 RAG 的输入；
- **不能**返回 `{code,message,data}` JSON 包装，否则知识库里会存一段 JSON；
- 错误码语义（DeepTutor 会转成用户提示）：
  - 401/403：拒绝
  - 415：不支持的文件类型
  - 422：无法解析
  - 429：限流

### 2.3 其他事实

- DeepTutor 的 Tika 引擎不做扩展名白名单（`supported_formats()` 返回空集，交给服务端判断）；
- 也就是说，选 Tika 后 **PDF / 图片 / DOCX / PPTX / XLSX / EPUB / TXT 等都会发过来**；
- 你的服务必须对不支持的类型给出 415，否则该文件解析失败。

---

## 3. 需要新增的接口（Tika 兼容门面）

### 3.1 路由

在 `internal/http/router/router.go` 增加：

```go
r.GET("/version", h.Version)
r.PUT("/tika", h.Tika)
```

保留现有 `/ocr`、`/slide_match`、`/health`。

### 3.2 Handler

```go
// internal/http/handler/tika_handler.go
package handler

import (
	"mime"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

func (h *OCRHandler) Version(c *gin.Context) {
	c.String(http.StatusOK, "4.0.0-ocr-api")
}

func (h *OCRHandler) Tika(c *gin.Context) {
	raw, err := c.GetRawData()
	if err != nil || len(raw) == 0 {
		c.String(http.StatusBadRequest, "empty body")
		return
	}

	name := filenameFromDisposition(c.GetHeader("Content-Disposition"))
	md, err := h.svc.ParseDocumentToMarkdown(c.Request.Context(), name, raw)
	if err != nil {
		if isUnsupported(err) {
			c.String(http.StatusUnsupportedMediaType, "unsupported file type")
			return
		}
		c.String(http.StatusUnprocessableEntity, "parse failed: "+err.Error())
		return
	}

	c.Data(http.StatusOK, "text/markdown; charset=utf-8", []byte(md))
}

func filenameFromDisposition(v string) string {
	if v == "" {
		return "upload.bin"
	}
	_, params, err := mime.ParseMediaType(v)
	if err != nil {
		return "upload.bin"
	}
	if n := params["filename"]; n != "" {
		return n
	}
	return "upload.bin"
}
```

> `mime.ParseMediaType` 能处理 `filename*=UTF-8''...`；若你的 Go 版本解析异常，可再手写 RFC 5987 解码兜底。

### 3.3 Service 接口扩展

`internal/service/ocr_service.go` 目前是：

```go
type OCRService interface {
	Recognize(ctx context.Context, imageBytes []byte, probability bool, charsets string, pngFix bool) (string, []float32, error)
	SlideMatch(ctx context.Context, targetBytes, backgroundBytes []byte, simpleTarget bool) (map[string]interface{}, error)
	Close() error
}
```

增加：

```go
ParseDocumentToMarkdown(ctx context.Context, fileName string, data []byte) (string, error)
```

### 3.4 返回 Markdown 的规范

- UTF-8，不要 BOM；
- 行与行之间用 `\n`，段落之间用空行；
- 多页 PDF 用 `## Page N` 分段；
- 不要整页拼成一行（会严重破坏 chunk 质量）；
- 表格能识别就输出 Markdown 表格，识别不了就按行输出，不要丢内容；
- 图片可插入占位说明（如 `[Image]`），但不要输出 base64。

示例：

```markdown
## Page 1

第一行中文 English line
第二行 混合内容 123

第二段文字……

## Page 2

……
```

---

## 4. 多行中英文识别的接口设计（本服务自己的 `/ocr`）

Tika 门面是给 DeepTutor 用的；`/ocr` 可以继续作为内部/调试接口，但要从“单行识别”升级为“多行识别”。

### 4.1 现状问题

当前 `common.onnx` + `common_old.charset.json` 是 **ddddocr 单行识别**：

- 只能输出一行文本；
- 输入整页图片时，识别结果基本不可用；
- 没有文字检测（det），无法定位多行。

### 4.2 建议的请求参数

```http
POST /ocr
Content-Type: multipart/form-data

file=<图片或PDF>        # 与 image 二选一
image=<base64>          # 允许 data:image/... 前缀，沿用现有逻辑
lang=auto               # auto | ch | en
mode=multi_line         # line | multi_line | document
return_boxes=false      # 是否需要每行坐标
max_pages=0             # PDF 最大页数，0=不限
```

### 4.3 建议的响应

```json
{
  "code": 0,
  "message": "ok",
  "data": {
    "text": "第一行中文 English line\n第二行 混合内容 123\n\n第二段……",
    "lines": [
      {
        "text": "第一行中文 English line",
        "box": [12, 30, 980, 64],
        "score": 0.987
      }
    ],
    "page_count": 1,
    "elapsed_ms": 321
  }
}
```

- `line` 模式：只返回单行，兼容现有调用方；
- `multi_line`：按检测框逐行返回；
- `document`：PDF/多页文档，按页组织；
- `return_boxes=false` 时 `lines` 可省略，减小响应。

`code` 沿用现有 `APIResponse` 风格（`internal/model/types.go`）。

---

## 5. 实现多行 OCR 的技术方案

### 5.1 模型选型（推荐 PaddleOCR / RapidOCR ONNX）

| 模型 | 文件示例 | 作用 | 大小 |
|---|---|---|---|
| DB 文本检测 | `ch_PP-OCRv4_det_infer.onnx` | 找每一行文字框 | ~5 MB |
| CRNN 文本识别 | `ch_PP-OCRv4_rec_infer.onnx` | 逐行识别中英文 | ~10 MB |
| 方向分类（可选） | `ch_ppocr_mobile_v2.0_cls_infer.onnx` | 处理倒置/旋转 | ~1 MB |
| 字典 | `ppocr_keys_v1.txt` | 6623 字符，中英数字符号 | 几十 KB |

- `ch` 模型同时支持中文、英文、数字和常见符号，`lang=auto` 直接用 ch 模型即可；
- 纯英文场景可换英文 rec 模型，速度更快；
- 模型来源：PaddleOCR 官方（Apache-2.0），RapidOCR 也有现成 ONNX 转换版。

> 现有 `common.onnx` 是单行识别模型，不要直接拿来做整页 OCR；建议保留它继续服务 `/ocr` 的旧调用方，新能力走新模型。

### 5.2 处理流程

```
输入（图片 / PDF 页）
  ↓
① 图像预处理：解码、EXIF 旋转、灰度/对比度可选
  ↓
② DB 检测：输出 N 个四边形文本框 + 置信度
  ↓
③ 框排序：按 y 中心从上到下；同一行内按 x 从左到右
  ↓
④ 逐行 CRNN 识别：crop -> resize 到 H=48 -> 识别 -> 置信度
  ↓
⑤ 行合并：相邻行间距小于阈值的视为同一段；段间输出空行
  ↓
⑥ Markdown 输出
```

### 5.3 PDF 处理

1. 优先尝试**抽取文字层**（如 `ledongthuc/pdf`、`pdfium`）；
2. 若某页文字层为空或字符数过低 → 判定为扫描页：
   - 用 `pdftoppm -r 200` 或 PDFium 渲染成 PNG（200–300 DPI）；
   - 走多行 OCR；
3. 输出 `## Page N` + 该页 Markdown；
4. 限制最大页数（默认 100），避免 300 秒超时。

### 5.4 Office / 其他格式

选 Tika 后 DeepTutor 会把 DOCX/XLSX/PPTX/EPUB 也发过来。两种处理：

- **推荐**：调用 LibreOffice headless 转 PDF → 再走 PDF 流程；
- **简化**：只支持 PDF/图片/纯文本，其余返回 `415`（DeepTutor 会提示该文件不支持）。

### 5.5 目录与文件建议

```
internal/onnx/detector.go        # DB 检测 + 后处理（框、NMS、排序）
internal/onnx/recognizer_multi.go# 多行识别（可复用现有 recognizer 的 session 管理）
internal/service/document_service.go # ParseDocumentToMarkdown：类型分发、PDF 渲染、Markdown 拼接
internal/model/types.go          # 增加 LineResult / DocumentResult
internal/config/config.go        # 增加 det/rec/cls 模型路径、DPI、最大页数
```

配置项建议：

```go
DetModelPath   string // OCR_DET_MODEL_PATH
RecModelPath   string // OCR_REC_MODEL_PATH
ClsModelPath   string // OCR_CLS_MODEL_PATH（可选）
KeysPath       string // OCR_KEYS_PATH
PDFDPI         int    // OCR_PDF_DPI，默认 200
MaxPages       int    // OCR_MAX_PAGES，默认 100
```

### 5.6 性能与资源

- ONNX Runtime 会话启动时加载；检测/识别会话可复用；
- 并发：ONNX 会话通常线程安全，但建议加信号量（如同时 2–4 个文档任务），避免 CPU 打满；
- 单页 200 DPI A4 图约 1654×2339，检测 + 识别在 N150 上约 1–3 秒/页，属可接受；
- 大 PDF 建议异步任务 + 轮询；但 DeepTutor 的 Tika 协议是同步 300 秒，所以必须限页或快速失败。

---

## 6. DeepTutor 配置步骤

1. 启动 OCR 服务（示例：`http://192.168.3.50:8000`，Windows PC 或 NAS 均可）；
2. 确认 NAS 上的 DeepTutor 容器能访问该地址：

```bash
sudo docker exec deeptutor curl -s http://192.168.3.50:8000/version
# 期望输出：4.0.0-ocr-api
```

3. DeepTutor → **Settings → Document Parsing**：
   - Engine：`Tika`
   - Server URL：`http://192.168.3.50:8000`
   - 点 **Test**，应显示版本号；
4. 保存后，新上传/重建索引的文档才会走 OCR；已有知识库需要重新索引；
5. 如果 OCR 服务在 NAS 本机：用 `http://192.168.3.148:8000`，**不要用 127.0.0.1**（容器内的 127.0.0.1 是容器自己）。

### 联调命令

```bash
# 1. 版本
curl -s http://192.168.3.50:8000/version

# 2. 单张图片
curl -s -X PUT http://192.168.3.50:8000/tika \
  -H "Content-Type: application/octet-stream" \
  --data-binary @page.png

# 3. 扫描版 PDF
curl -s -X PUT http://192.168.3.50:8000/tika \
  -H "Content-Type: application/octet-stream" \
  -H "Content-Disposition: attachment; filename*=UTF-8''scan.pdf" \
  --data-binary @scan.pdf
```

---

## 7. 注意事项与限制

| 项 | 说明 |
|---|---|
| 响应不能包 JSON | `/tika` 必须直接返回 Markdown 文本 |
| 300 秒超时 | DeepTutor 同步等待，PDF 需限页或提前失败 |
| 编码 | 必须 UTF-8，避免中文乱码 |
| 无鉴权 | Tika 协议不带认证，只放内网；不要暴露公网 |
| 机器不能休眠 | OCR 在 Windows PC 上时，需关闭睡眠/休眠并设置开机自启 |
| 防火墙 | 放行 8000 端口（或你自定义的端口） |
| 类型范围 | 选 Tika 后所有文件都会发过来，不支持的返回 415 |
| 缓存 | 同一文件重复解析会重复 OCR；可在服务端按 hash 缓存结果 |
| 日志 | 记录文件名、页数、耗时、失败原因，便于排查 |
| 质量 | Markdown 的行/段结构直接决定 RAG 检索质量，务必保留换行 |

---

## 8. 实施清单

- [ ] 路由增加 `GET /version`、`PUT /tika`
- [ ] `OCRService` 增加 `ParseDocumentToMarkdown`
- [ ] 引入 DB 检测模型 + CRNN 识别模型（PaddleOCR/RapidOCR ONNX）
- [ ] 实现检测后处理：框解码、NMS、按行排序
- [ ] 实现逐行识别与行/段合并
- [ ] PDF：文字层抽取 + 扫描页渲染（200 DPI）
- [ ] Office：LibreOffice 转 PDF（或返回 415）
- [ ] 输出 Markdown（页面分段、段落空行）
- [ ] 增加 `/ocr` 的 `mode=multi_line`、`return_boxes` 参数
- [ ] 配置项：模型路径、DPI、最大页数、并发数
- [ ] 联调：`/version`、`/tika`（png/pdf/docx）
- [ ] DeepTutor 选 Tika → Test → 建知识库验证检索

## 9. 验收标准

1. `GET /version` 返回 `4.0.0-ocr-api`；
2. `PUT /tika` 对 PNG/JPG 返回多行中文+英文 Markdown，行序正确；
3. 对扫描版 PDF 返回带 `## Page N` 的 Markdown，300 秒内完成；
4. DeepTutor Settings 的 Test 通过，新知识库能检索到扫描件内容；
5. 不支持的类型返回 415，DeepTutor 有清晰错误提示；
6. 服务连续处理 10 个文档无内存泄漏、无崩溃。
