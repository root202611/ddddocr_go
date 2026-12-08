# OCR-002 打通图片到结构化多行中英文结果

状态：done。优先级：P1。标签：completed。执行类型：AFK。日期：2026-12-07。

## Parent

[OCR-000](OCR-000-deeptutor-ocr.md)，覆盖 US-01、US-04、US-05。

## What to build

交付可演示的 `/ocr/document` 图片链路：文件或 Base64 输入，经检测、透视裁剪、单行识别和排序，返回符合 [规格](../docs/deeptutor-ocr-spec.md) 的全文、逐页逐行结果及可选原图四点坐标。此阶段 PDF 明确返回 415，后续工单扩展。

应用统一持有 ORT 环境，旧识别器与新模型独立会话；文档功能默认禁用，启用且依赖不就绪时新接口 503，旧服务继续使用。首条链路即实施请求体/文件/像素上限、单任务无排队、读取期限、取消和任务总预算，不延后基础保护。文件拆分与测试入口见实施计划 Task 2。

## Acceptance criteria

- [x] 旧 `/ocr`、滑块和健康接口契约测试通过，不改变默认返回结构。
- [x] PNG/JPEG 的中英文混排、空格、透明背景、EXIF 方向和轻微倾斜固定样例通过。
- [x] 结构化响应与规格一致；坐标还原正确，模型分数真实，return_boxes=false 仅省略 box。
- [x] 双输入、非法 Base64、超限、损坏和非空无文字按规格失败。
- [x] 禁用/依赖失败返回 503；满额返回 429；慢上传和处理预算可实际终止相应工作。
- [x] ORT 环境只初始化一次，所有会话关闭后才销毁；新旧调用能共存。
- [x] 纯逻辑/HTTP 测试与真实模型集成测试分别执行并记录，图片质量达到 CER 门槛。

## Blocked by

无；前置 [OCR-001](OCR-001-qualification.md) 已完成。其本机选型证据见 [模型契约](../docs/deeptutor-ocr-model-contract.md)；开工时使用 PP-OCRv5 mobile det/rec、18383 项字典及固定预后处理，不能再沿用原分析的 OCRv4 字典。PDF 后端已固定 Poppler Windows 26.09.0-0，本单阶段仍仅开放图片。

## 实施记录

2026-12-07 完成实现与本机验证；2026-12-08 用户审核通过并授权提交。开发分支为 `feat/ocr-002-image-api`；已审核的 OCR-001 提交 `116e84f` 已推送远程 main。

交付独立 `internal/document` 服务、Go 图像与 DB 几何处理、PP-OCRv5 mobile 原生 det/rec/CTC、共享 ORT 生命周期、新配置与 JSON Handler。生产不调用 Python/OpenCV。PNG/JPEG 可用；PDF 返回 415，`/version`、`/tika` 保持 404。模型或配置错误仅使新接口 503。

实际命令和结果（均退出 0，进程级环境设置见 [运行说明](../docs/deeptutor-ocr-image-api.md)）：

- `go test ./... -count=1` 与 `go vet ./...`：普通测试、旧响应基线及静态检查通过。
- 设置 `OCR_VALIDATION_REPORT` 后运行 `go test -tags document_integration ./internal/... -count=1`：真实模型和真实 HTTP 通过；11 图、965 参考字符、10 编辑，总体 CER 1.0363%，最差 6.6667%，行序全部通过。分数及原图坐标见 [机器结果](../docs/deeptutor-ocr-image-api-validation.json)。
- `go test -race -tags document_integration ./internal/... -count=1`：使用本机已有 GCC 15.2 外部链接通过，onnx 包实测 44.698 秒。旧默认 GCC 8 的 race 程序曾在运行测试前以 0xc0000139 退出；未修改全局工具链设置。
- `python -B scripts/documentcheck/smoke_image_api.py`：最终连续三次退出 0；默认禁用、坏模型、启用三种完整进程全部通过。包括旧验证码 `MtJe`、文件/Base64 文本分数一致及并发一份 200、一份 429/Retry-After，见 [最终进程记录](../docs/deeptutor-ocr-image-api-smoke.json)。自己的服务进程和临时构建目录均已清理。
- 真实 TCP 的拒绝上传、慢上传、慢响应写期限及 keep-alive 相关测试重复十次通过；原有验证工具 `python -B -m unittest discover -s scripts/documentcheck -p 'test_*.py'` 的 29 项测试通过。

已验证并修复的边界：推理完成后先释放计算槽，不让慢响应占住名额；合并外接框略越界时保留 BORDER_REPLICATE 裁剪、仅夹紧导出坐标；提前拒绝先 flush 完整错误响应再有界 drain，避免 Windows 正常上传客户端收到连接重置。上述问题均有先失败后通过的回归测试。

限制：本阶段证据是开发机固定合成图片，不代表真实教材、另一台干净 Win10、N150、50 文档稳定性或 NAS DeepTutor 已验收。纯 Go 检测只取外轮廓，与 OpenCV RETR_LIST 不完全等价，差异见运行说明。新功能默认关闭，需显式配置新模型路径；`build.bat` 分发升级留给 OCR-007，不将本机可运行误报为可跨机分发。
