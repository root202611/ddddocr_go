# DeepTutor OCR 文档索引

本目录记录多行中英文识别及 DeepTutor 对接需求。OCR-001 至 OCR-006 已完成本机功能及有界资源筛查，原始 EXE 默认禁用文档能力。OCR-007 已交付内部技术包与本机联调证据，文档启动脚本显式启用；干净 Win10/缺 VC 环境仍待人工验证，工单保持 blocked，NAS 未验收。

| 文档 | 内容 |
|---|---|
| [需求与接口规格](deeptutor-ocr-spec.md) | 首期范围、接口契约、资源限制、质量和部署验收 |
| [实施计划](deeptutor-ocr-implementation-plan.md) | 模块边界、实施顺序、验证方法和工单对应关系 |
| [选型验证报告](deeptutor-ocr-qualification.md) | 固定样例质量、内存、实际 Go/ORT 张量重放结果 |
| [完整机器结果](deeptutor-ocr-qualification.json) | 逐页参考/实测文字、模型元数据、错误和数值比较 |
| [模型与实现契约](deeptutor-ocr-model-contract.md) | 候选对比、固定资源、预后处理、字典和后续实现限制 |
| [图片文档接口](deeptutor-ocr-image-api.md) | OCR-002 的启用方式、请求参数、资源边界与验证命令 |
| [Tika 图片接口](deeptutor-ocr-tika-image-api.md) | OCR-003 版本检查、原始字节上传、纯 Markdown 及协议边界 |
| [Tika 本机进程实测](deeptutor-ocr-tika-image-smoke.json) | 禁用、坏模型、启用三配置的实际请求、共享并发与清理结果 |
| [原生文字 PDF 接口](deeptutor-ocr-native-pdf-api.md) | OCR-004 PDF 配置、逐页结果、空白保留、整份失败与资源边界 |
| [原生 PDF 进程实测](deeptutor-ocr-native-pdf-smoke.json) | 四配置实际请求、null 字段、空白中间页及阶段性拒绝记录 |
| [扫描与混合 PDF](deeptutor-ocr-scanned-pdf-api.md) | OCR-005 auto/force、逐页唯一来源、坐标与资源边界 |
| [扫描/混合真实质量](deeptutor-ocr-scanned-pdf-validation.json) | 独立 auto/force CER、行序、真实分数/坐标与样例哈希 |
| [扫描/混合进程实测](deeptutor-ocr-scanned-pdf-smoke.json) | 四配置 1127 项检查、两个入口一致性及清理记录 |
| [资源控制与异常验证](deeptutor-ocr-resource-controls.md) | OCR-006 任务日志、真实 TCP 取消与限额、采样边界 |
| [50 文档资源实测](deeptutor-ocr-resource-endurance.json) | 本机有界筛查、原始指标及保留的历史句柄告警 |
| [Windows 包操作说明](deeptutor-ocr-operations.md) | OCR-007 构建、启用、配置、运行库、路径及验收边界 |
| [实际包验证报告](deeptutor-ocr-release-validation.json) | 本机完整包、四运行组合、真实接口与故障模拟 |
| [PDF 后端证据](deeptutor-ocr-pdf-backend.md) | Poppler 来源、依赖、许可证、工具接口和实际测试 |
| [旧接口基线](deeptutor-ocr-legacy-baseline.json) | 原服务的 OCR、滑块、健康接口实际请求结果 |
| [重复运行方法](../scripts/documentcheck/README.md) | 资源准备、质量验证、测试命令与失败约定 |
| [工单索引](../issues/README.md) | 本地需求工单及实施工单状态 |

根目录的 [DEEPTUTOR_OCR_INTEGRATION.md](../DEEPTUTOR_OCR_INTEGRATION.md) 保留为原始分析材料。实施以本目录规格为准；原文中修改旧 `/ocr` 返回结构、Tika 是唯一远程引擎、默认 100 页保证不超时等建议不再采用。

模型地址、校验值及参数固定于 [resources.json](../scripts/documentcheck/resources.json)。模型与 PDF 大型工具包不提交 Git，需按重复运行说明准备。选型报告的通过仅覆盖本机合成数据及原生推理兼容性，不代表真实教材、另一台 Win10 或 NAS 已验收。
