# DeepTutor 多行 OCR 实施计划

日期：2026-12-07，更新：2026-12-08。状态：OCR-001 至 OCR-006 已完成本机功能和有界资源筛查；OCR-007 已实现内部技术包并完成本机联调，干净目标机/缺 VC 验证未执行，保持 HITL blocked。NAS 验收待执行。

**Goal:** 在保留旧接口的基础上，提供图片/PDF 单栏中英文解析与 DeepTutor Tika 接入。

**Architecture:** 应用持有唯一 ONNX Runtime 环境；旧识别器与文档识别器拥有独立会话。文档解析服务统一生成结构化结果，JSON 与 Markdown Handler 分别输出，PDF 后端通过独立适配器调用。

**Tech Stack:** 当前 Go 1.25、Gin、onnxruntime_go、Go 图像处理；OCR-001 已固定 PP-OCRv5 mobile det/rec、18383 项字典及 Poppler Windows 26.09.0-0，见模型契约与资源清单。

执行依据：[需求规格](deeptutor-ocr-spec.md)。任务入口：[工单索引](../issues/README.md)。执行时可使用 `executing-plans` 或 `subagent-driven-development`，以各工单验收结果推进。

## 1. 两阶段执行规则

阶段 A 执行 OCR-001，产出实测选型报告和验收集。阶段 B 才实施 OCR-002 至 OCR-008。模型张量形状、字典及 PDF 工具接口以报告为准，不在验证前编造完整推理代码。报告若发现单栏任务不满足 CER 门槛，继续验证候选，不将下游标记为可开工。

用户已指定使用本地 Markdown 工单，不发布到 GitHub/Gitea；本次不创建根 AGENTS/CLAUDE 配置或自动提交。工单状态规则在 `issues/README.md`。实施者将状态和验证记录写回对应工单，外部环境未验证时保持未完成。

## 2. 文件与责任规划

以下是实施时新增/调整的路径规划，并非所有规划文件都已交付。OCR-001 已完成验证工具与样例；OCR-002 将检测几何拆到 `internal/document/detection.go`、检测推理合入 `internal/onnx/document_recognizer.go`，布局组装放在 `internal/document/service.go`。PDF/Tika 等路径留待后续任务。

| 路径 | 责任 |
|---|---|
| `internal/onnx/runtime.go` | 环境单次初始化、会话关闭顺序和退出清理 |
| `internal/onnx/recognizer.go` | 旧识别器使用共享环境，保持推理行为与接口契约 |
| `internal/onnx/document_detector.go` | 检测预处理、输出解析及原图四点框 |
| `internal/onnx/document_recognizer.go` | 配套识别模型、字典、CTC 解码与分数 |
| `internal/document/types.go` | DocumentRequest/Result、PageResult、LineResult、错误分类 |
| `internal/document/image.go` | 图片类型、尺寸、透明背景、EXIF、透视裁剪与坐标映射 |
| `internal/document/layout.go` | 单栏行顺序、段落和 Markdown 转义 |
| `internal/document/service.go` | 文档业务入口、并发名额、期限和结果组装 |
| `internal/document/pdf.go` | PDF 后端接口和逐页策略，不持有模型环境 |
| `internal/document/pdf_backend.go` | OCR-001 固定后端的调用、错误映射、取消和清理 |
| `internal/http/handler/document_handler.go` | JSON 上传接口、参数/限额与错误映射 |
| `internal/http/handler/tika_handler.go` | 原始字节入口、中文文件名和 Markdown 响应 |
| `internal/http/router/router.go` | 注册新路由和注入文档服务，保留旧路由 |
| `internal/config/config.go` | 新配置的默认值、范围和就绪条件 |
| `cmd/server/main.go` | 组合环境、两类识别器、PDF 后端与服务 |
| `testdata/document/` | 小型合成固定样例、参考文本和页序；真实资料不无授权入库 |
| `cmd/documentcheck/main.go` | 可复现的选型/质量/性能验证 CLI |
| `build.bat` | 完整 release 打包、缺件失败和构建检查 |
| `docs/deeptutor-ocr-qualification.md` | OCR-001 产出，记录来源、SHA-256、张量和 PDF 工具契约 |
| `docs/deeptutor-ocr-operations.md` | OCR-007 产出，配置、部署、错误排查与联调命令 |
| `docs/deeptutor-ocr-acceptance.md` | OCR-008 产出，目标机与 NAS 的实测结果 |

测试代码与上述实现文件同目录，使用 `_test.go`。原 `internal/service/OCRService` 保持职责，不为 PDF 扩展它。实现时可调整文件拆分，但必须保持职责与工单可追溯。

业务依赖约定：`DocumentService.Parse(ctx context.Context, req DocumentRequest) (DocumentResult, error)`；`DocumentRequest` 包含输入字节、文件名、收紧后的页数上限和 OCR 模式；`return_boxes` 只控制响应序列化，不改变识别。`DocumentResult` 按规格保留逐页信息。分类错误由 HTTP 层映射状态，算法层不导入 Gin。

## 3. 任务与验证

### Task 1 / OCR-001：选型和固定验收集

- [x] 保存当前旧接口响应基线；建立样例参考文字、页序、来源和 CER 计算规则。
- [x] 为候选检测/识别模型记录下载地址、版本、SHA-256、许可证、ORT API/opset 兼容、输入形状/归一化、输出类型、字典和分数规则，使用真实 ORT 推理证明可用。
- [x] 验证 PDF 后端的原生中英抽字、页数尺寸、栅格内容检测、逐页渲染、加密错误及 Windows 分发依赖；选择单一首期后端。
- [x] 新增选型验证 CLI 和独立验证入口，完成 qualification 报告，附实际命令、机器信息与结果，不填假数据。
- [x] 质量门槛通过后，按报告更新后续任务的具体模型/PDF 实现细节和配置路径。

执行证据：[自动报告](deeptutor-ocr-qualification.md)、[模型契约](deeptutor-ocr-model-contract.md)、[PDF 后端证据](deeptutor-ocr-pdf-backend.md)。实际数据为 11 图、7 PDF、1727 字符、12 编辑；总体 CER 0.6948%，最差页面 6.6667%，Go 原生真实张量重放通过。模型为 PP-OCRv5 mobile，不再按原始建议的 OCRv4/6623 项字典实现。

验证入口在该工单中实现并固定为 `go run ./cmd/documentcheck --manifest testdata/document/manifest.json --report docs/deeptutor-ocr-qualification.md`。命令必须返回可区分成功/失败的退出码；无模型或 PDF 工具时应明确失败，不跳过宣称通过。

### Task 2 / OCR-002：图片上传到结构化多行结果

- [x] 先补旧 `/ocr` 响应契约测试，再调整运行时所有权，验证关闭全部会话后才销毁环境。
- [x] 编写图片入口与伪推理器测试，覆盖文件/Base64、双输入错误、请求大小、像素和无有效文字情况；验证新路由不影响旧接口。
- [x] 按报告实现配套检测、透视裁剪、识别和置信度；用原图坐标验证旋转、缩放、padding 还原。
- [x] 接通独立文档服务与 `/ocr/document`；本阶段图片可用，PDF 暂返回 415，并在工单中记录阶段性格式范围。
- [x] 加入默认单任务无排队、取消检查、240 秒预算和读取限制；文档禁用/初始化失败时新接口 503，旧服务继续运行。

实际测试位于 `internal/document/image_test.go`、`detection_test.go`、`service_test.go`，以及 `internal/http/handler/document_handler_test.go`、`legacy_contract_test.go`、`internal/onnx/*_test.go`；真实推理和真实模型 HTTP 测试使用 `document_integration` build tag。

验证：`go test ./internal/document ./internal/http/handler ./internal/config -v`，再运行 `go test -tags document_integration ./internal/... -v`，分别要求纯逻辑通过和真实图片 CER 达标。发布阶段不得跳过后者。

执行证据：[图片接口说明](deeptutor-ocr-image-api.md)、[原生机器结果](deeptutor-ocr-image-api-validation.json)、[实际进程联调](deeptutor-ocr-image-api-smoke.json)。全量普通测试、vet、带真实模型的集成测试和 native race 均退出 0；11 图、965 字符、10 编辑，CER 1.0363%，行序通过。实际进程 smoke 连续三次通过。PDF、真实教材、目标干净 Win10、50 文档稳定性与 NAS 验收不计入本阶段完成项。

### Task 3 / OCR-003：DeepTutor 协议图片链路

- [x] 新建 `tika_handler.go` 与测试，验证 `/version` 版本标识、就绪失败及纯文本响应。
- [x] 以同一张图测试原始字节上传、RFC 5987 中文文件名、缺文件名、扩展名伪装和请求超限。
- [x] 验证 `/tika` 与 JSON 接口文字及行序一致，响应是 UTF-8 Markdown，错误不是 200。
- [x] 新增调用样例并标注只是 Tika 子集；此阶段 PDF 暂返回 415。

验证：`go test ./internal/http/handler -run 'TestTika|TestVersion' -v`。真实服务用 `curl.exe -i http://127.0.0.1:8000/version` 和 `curl.exe -i -X PUT http://127.0.0.1:8000/tika -H "Content-Type: application/octet-stream" --data-binary "@testdata/document/images/mixed.png"`，预期分别 200 版本文本、200 多行 Markdown。

执行证据：[Tika 图片说明](deeptutor-ocr-tika-image-api.md)、[实际进程报告](deeptutor-ocr-tika-image-smoke.json) 和 [OCR-003 工单](../issues/OCR-003-tika-image-adapter.md)。全量普通测试、vet、带真实模型的集成及 native race 均退出 0；最终进程脚本连续两次通过，每次三配置共 177 项检查，不依赖客户端重试。NAS/真实 DeepTutor 知识库、PDF 与目标分发包不在本阶段完成项内。

### Task 4 / OCR-004：原生文字 PDF 完整导入

- [x] 新增 PDF 后端适配和测试，固定工具版本/调用参数/退出码，不拼 shell 命令。
- [x] 实现逐页抽字、页数/尺寸/栅格检查；原生有效且无栅格图时输出 `text_layer` 结果。
- [x] 将新能力同时接入 JSON 与 Tika 入口；在扫描能力完成前，需 OCR 的 PDF 整份返回 422，不能输出残缺页。
- [x] 验证中文文件名、空白页、页序、加密/损坏文件和页数超限；文字层分数/坐标输出 null，Markdown 保留分页。

验证：`go test ./internal/document ./internal/http/handler -v` 和 `go test -tags document_integration ./internal/document -run TestNativePDF -v`；多页 PDF 总页数、逐页内容和原生空格必须与固定参考一致。

执行证据：[原生 PDF 说明](deeptutor-ocr-native-pdf-api.md)、[实际进程报告](deeptutor-ocr-native-pdf-smoke.json) 与 [OCR-004 工单](../issues/OCR-004-native-pdf.md)。最终普通全量测试、vet、真实模型/工具集成和 native race 均退出 0。四配置 424 项实际检查通过，包含原生双页及空白中间页、两个入口一致、加密/损坏/栅格拒绝与旧图片回归；固定样例未改，PDF 后端无生产 Python 依赖。默认仍关闭，启用新增必填 PDF 后端路径；扫描/混合 OCR 留给 Task 5。

### Task 5 / OCR-005：扫描和混合 PDF 完整导入

- [x] 按规格实现 auto/force 策略，扫描页及含栅格内容的页整体渲染 OCR，弃用该页原抽字结果。
- [x] 实现逐页临时目录、渲染像素和临时总量限制，以及失败/取消后子进程退出和清理。
- [x] 同时验证两种接口上的原生+扫描混合文档、文字+扫描图混合页及强制 OCR。
- [x] 设置任一页失败整份非 2xx；保留真正空白页，非空未识别页 422。

验证：`go test -tags document_integration ./internal/... -v`；参考文本中同一段内容不得重复，所有页号连续且与原文件一致，扫描与混合样例按规格计算 CER。

执行证据：[OCR-005 说明](deeptutor-ocr-scanned-pdf-api.md)、[原生真实质量](deeptutor-ocr-scanned-pdf-validation.json)、[实际进程记录](deeptutor-ocr-scanned-pdf-smoke.json) 与 [工单](../issues/OCR-005-scanned-mixed-pdf.md)。最终普通测试、vet、真实集成和 native race 均退出 0；auto/force 分开各 9 页 762 字符 2 编辑，CER 0.2625%，最差页 1.3793%，顺序全通过。四配置完整进程脚本最终连续两次通过，每次 1127 项检查，无请求重试。基线样例、模型及历史报告未修改；50 文档资源耐久及实际 NAS/目标机仍留给后续任务。

### Task 6 / OCR-006：受限资源和异常链路验收

- [x] 扩展贯穿两种接口的边界测试：超大请求、解码后超大、像素/页数/临时空间上限、慢上传、429、503、504、客户端断开。
- [x] 用可控阻塞的 PDF/推理替身验证处理期限，证明响应失败后不继续剩余页；已运行的原生调用完成后释放资源。
- [x] 加入任务 ID、格式、页数、耗时、失败类别日志，不打印原图/Base64及全文；验证新旧接口并发和版本/健康响应。
- [x] 执行真实模型 50 文档稳定性测试，记录句柄、私有内存、峰值和清理结果；修复持续增长、名额泄漏及僵尸子进程。

验证：`go test ./internal/... -v` 和带 `document_integration` 的全套集成测试。支持 race 的构建环境额外执行 `go test -race ./internal/...`；若工具链不支持，记录原因，不能把未执行写为通过。

执行证据：[资源控制说明](deeptutor-ocr-resource-controls.md)、[真实耐久报告](deeptutor-ocr-resource-endurance.json) 和 [OCR-006 工单](../issues/OCR-006-resource-controls.md)。全量普通、vet、真实集成和完整 tagged native race 均退出 0，开发工具 52 测试通过。最终 14 预热后 50 文档/78 页、两入口各 25 次均成功，私有内存首末批 190.535 -> 184.223 MiB，句柄 235 -> 237 后稳定，所有已观察后代和临时目录清理。早期 +16 句柄告警及失败批趋势保留，机制尚未归因，不宣称历史告警已修复或永无泄漏；本机有界筛查经人工复核接受，不能替代目标机长期观测。

### Task 7 / OCR-007：独立 Windows release 包

- [x] 修改 `build.bat`，构建、必需文件存在性/校验及复制任何一步失败均非零退出；保留旧模型和字符表。
- [x] 打包文档模型、字典、选定 PDF 工具及其依赖/许可证，生成启动脚本与样例环境变量配置；文档启动脚本显式启用新能力。
- [x] release 中不包含用户教材、临时文件或本机私密配置，启动时资源路径按明确基目录解析。
- [x] 新增 operations 文档，说明 Win10 x64、VC/ORT 运行库、PDF 后端、端口、休眠、日志和故障诊断；按实际 PowerShell/cmd 给出命令。
- [ ] 在另一台 Win10 或干净 VM 验证完整包，以及故意缺件/运行库错误时的日志，不能只以开发机启动为验收。

验证：`go test ./...`、`go build -o release/ocr_api.exe ./cmd/server`，随后运行实际 `build.bat` 验证打包分支与四个接口。目标机不可用时工单保持验证未完成。

执行证据：[操作说明](deeptutor-ocr-operations.md)、[本机实际包报告](deeptutor-ocr-release-validation.json)、[工单](../issues/OCR-007-windows-release.md)。1161 文件包的完整校验、四种配置、38 次 HTTP、207 项文档断言及缺件/错误 PE/真实 batch 失败通过。修复了 catalog 漏项假成功、配置大小写误放行和固定 Poppler 中文安装目录兼容问题；中文路径依赖已有 ASCII 8.3 别名，否则明确拒绝。固定 Go1.25.0 与许可证一致。没有干净 Win10/缺 VC 记录，整单不关闭，不能把开发机成功当成目标机通过。

### Task 8 / OCR-008：目标机质量及 NAS 知识库验收

- [ ] 记录实际 DeepTutor 版本、镜像标识、网络路径和客户端配置，核对与 v1.7.5 协议差异。
- [ ] 使用固定样例重测 CER、行序/页序、整文档 p50/p95、峰值内存和超时；记录 CPU/OS/模型哈希。
- [ ] 经已授权的 NAS 环境完成 Test、新测试知识库导入以及中文/英文/跨页检索；未获实际环境访问时记录阻塞，不推断通过。
- [ ] 编写 acceptance 报告，记录失败样例和各项证据；满足需求工单全部标准后才关闭父工单。

最终验证除自动测试外还包含真实知识库检索截图或日志、版本与实测报告。模型变更后需重建测试知识库，不复用旧解析缓存作为证据。

## 4. 工单依赖与完成标准

执行顺序为 OCR-001 -> OCR-002 -> OCR-003 -> OCR-004 -> OCR-005 -> OCR-006 -> OCR-007 -> OCR-008。每个任务交付一个可独立验证的增量：选型证据、图片 JSON、图片 Markdown、原生 PDF、扫描/混合 PDF、异常稳定性、可分发包、实际知识库结果。

检查任何任务完成前，填写实际执行命令、退出码、关键结果和剩余限制。没有模型、PDF 工具、目标机器或 NAS 时，记录真实阻塞；不把替身单测通过当真实推理通过，也不在本轮创建文档时勾选实施验收项。
