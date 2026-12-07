# DeepTutor OCR 文档索引

本目录记录多行中英文识别及 DeepTutor 对接需求，当前阶段为文档与工单准备，功能尚未实现。

| 文档 | 内容 |
|---|---|
| [需求与接口规格](deeptutor-ocr-spec.md) | 首期范围、接口契约、资源限制、质量和部署验收 |
| [实施计划](deeptutor-ocr-implementation-plan.md) | 模块边界、实施顺序、验证方法和工单对应关系 |
| [工单索引](../issues/README.md) | 本地需求工单及实施工单状态 |

根目录的 [DEEPTUTOR_OCR_INTEGRATION.md](../DEEPTUTOR_OCR_INTEGRATION.md) 保留为原始分析材料。实施以本目录规格为准；原文中修改旧 `/ocr` 返回结构、Tika 是唯一远程引擎、默认 100 页保证不超时等建议不再采用。

模型地址、文件校验值、PDF 工具版本及实测性能由 [OCR-001](../issues/OCR-001-qualification.md) 输出至 `docs/deeptutor-ocr-qualification.md`。此报告尚未产生，不能据此声称模型已验证或功能已可用。
