# OCR API 迁移实施 TODO

## 1. 需求分析
- 现状：`D:\PythonP\ocr-fastapi\ocr_api.py` 通过 Python Web 框架暴露 OCR 接口，核心是接收图片后调用 OCR 推理服务。
- 目标：改为 Go + Gin 实现 API，并由 Go 直接加载 ONNX 模型进行 OCR 推理。
- 必要接口：`POST /ocr`。
- 输入兼容要求：
  - 支持 `multipart/form-data` 文件上传字段 `file`。
  - 支持表单字段 `image`（base64，允许带 `data:image/...;base64,` 前缀）。
  - 可选参数：`probability`、`charsets`、`png_fix`（沿用旧接口语义，先兼容解析，未实现功能时可先占位）。
- 输出兼容要求：统一 JSON 结构：`{ code, message, data }`。
- 运行要求：服务监听端口（建议默认 `:8000`），提供基础健康检查 `GET /health`（可选但建议）。

## 2. 技术方案

### 2.1 技术选型
- Web 框架：`gin-gonic/gin`。
- ONNX 推理：Go 调用 ONNX Runtime（建议 `yalue/onnxruntime_go` 或等价可维护封装）。
- 图像处理：Go 标准库 `image` + `golang.org/x/image`（必要时）做预处理。

### 2.2 架构拆分
- `cmd/server/main.go`：程序入口，加载配置、模型、启动 Gin。
- `internal/http/handler/ocr_handler.go`：`/ocr` 入参解析、错误处理、响应包装。
- `internal/http/router/router.go`：路由注册。
- `internal/service/ocr_service.go`：OCR 业务流程（预处理 -> 推理 -> 后处理）。
- `internal/onnx/runtime.go`：ONNX Runtime 会话初始化、推理调用、资源释放。
- `internal/model/types.go`：请求/响应 DTO。
- `configs/config.yaml`（或环境变量）：模型路径、端口、阈值等。

### 2.3 /ocr 处理流程
1. 从 `file` 或 `image` 读取图片字节，二者至少一个。
2. 若为 base64，清理 data URL 前缀后解码。
3. 解码图片并执行模型所需预处理（resize/normalize/CHW/NCHW）。
4. 调用 ONNX 会话执行推理。
5. 后处理输出 logits/probability，映射字符集得到文本。
6. 返回统一 JSON。

### 2.4 兼容与稳定性
- 统一错误码：参数错误 `400`，推理失败 `500`。
- 模型在服务启动时预加载，避免请求时重复加载。
- 会话并发策略：
  - 若 ONNX 会话线程安全，直接复用单例。
  - 若不安全，用对象池或互斥保护。
- 增加超时与最大上传大小限制，防止大图拖垮服务。

## 3. 可实施步骤（执行清单）
- [ ] Step 1: 初始化 Go 项目结构（`cmd/`, `internal/`, `configs/`）。
- [ ] Step 2: 引入依赖（Gin、ONNX Runtime Go 封装、图像处理库）。
- [ ] Step 3: 定义统一响应结构与错误处理中间件。
- [ ] Step 4: 实现请求解析：`file`/`image(base64)` 双输入兼容。
- [ ] Step 5: 实现 ONNX Runtime 初始化与模型加载（启动时加载）。
- [ ] Step 6: 实现 OCR 预处理逻辑（按模型输入尺寸与归一化规则）。
- [ ] Step 7: 实现推理调用与后处理（解码文本，可选概率输出）。
- [ ] Step 8: 实现 `POST /ocr` 路由与 handler，接通 service。
- [ ] Step 9: 增加 `GET /health` 与基础日志。
- [ ] Step 10: 编写最小可用测试（参数校验、base64 解码、接口联调）。
- [ ] Step 11: 本地联调（curl/Postman）并对齐旧接口返回格式。
- [ ] Step 12: 补充 README（启动方式、参数说明、示例请求）。

## 4. 风险与前置确认
- ONNX 模型的输入输出张量名、shape、预处理规则必须明确，否则识别结果会偏差。
- `charsets` 的来源和编码规则需确认（内置文件/请求参数/模型绑定）。
- `png_fix` 在旧实现中的具体行为需确认；若不可复现，先定义为兼容参数并记录限制。
- Windows/Linux 下 ONNX Runtime 动态库加载路径不同，需在部署说明中明确。

## 5. 验收标准
- `POST /ocr` 可通过 `file` 与 `image(base64)` 两种方式成功识别。
- 返回结构与旧服务兼容：`code/message/data`。
- 常见异常有明确报错：缺参、base64 非法、图片解码失败、模型推理失败。
- 单机并发下接口稳定，无明显资源泄漏。
## 6. /slide_match 迁移任务（新增）

### 6.1 目标
- 将 `D:\PythonP\ocr-fastapi\ocr_api.py` 的 `/slide_match` 接口迁移到 Go 项目。
- 对外接口保持兼容：
  - 路由：`POST /slide_match`
  - 入参：`target_file/background_file` 或 `target/background(base64)`
  - 可选：`simple_target`（默认 false）
  - 返回：`{code,message,data}`，其中 `data` 结构包含 `target_y` 和 `target` 坐标数组。

### 6.2 迁移方案
- Handler 层
  - 新增 `/slide_match` 参数解析与校验逻辑。
  - 复用图片解码逻辑，兼容文件与 base64 两种输入。
  - 对齐错误消息：`Both target and background must be provided`。
- Service 层
  - 新增 `SlideMatch` 方法（挂在当前推理服务实现上）。
  - `simple_target=false` 时优先尝试透明通道提取目标块；失败后回退 `simple_target=true` 再匹配一次。
- 算法层（Go 实现）
  - 图像解码 -> 灰度边缘图（Canny 近似） -> 模板匹配（NCC） -> 输出最佳位置。
  - 输出字段对齐 Python：
    - `target_y`: 目标图裁切起始 y
    - `target`: `[x1,y1,x2,y2]`

### 6.3 执行步骤
- [x] Step A: 更新 `todo.md`（本条目）
- [x] Step B: 扩展服务接口，增加 `SlideMatch`
- [x] Step C: 新增 `/slide_match` handler 与参数校验
- [x] Step D: 注册 `/slide_match` 路由
- [x] Step E: 实现图像处理与模板匹配逻辑
- [x] Step F: 添加最小单测（构造背景+模板验证坐标）
- [x] Step G: 运行 `go test ./...`，修复直到通过

### 6.4 验收标准
- `/slide_match` 与 Python 接口入参形式一致。
- 缺参/空文件时返回 `400` + `Both target and background must be provided`。
- `simple_target=false` 与 `true` 均可返回有效坐标。
- 返回格式与旧服务一致。

