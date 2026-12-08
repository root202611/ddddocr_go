# DeepTutor OCR 本地工单

此目录是本功能的工单记录位置，采用本地 Markdown，不创建远程工单。创建日期：2026-12-07，更新：2026-12-08。OCR-001 至 OCR-006 已完成本机功能与有界资源筛查；OCR-007 已交付内部技术包和本机联调证据，但干净目标机/缺 VC 环境仍待 HITL 验证，因此保持 blocked。NAS 未验收，历史句柄告警仍保留。

规格：[docs/deeptutor-ocr-spec.md](../docs/deeptutor-ocr-spec.md)。计划：[docs/deeptutor-ocr-implementation-plan.md](../docs/deeptutor-ocr-implementation-plan.md)。

| 编号 | 工单 | 状态 | 标签 | 前置依赖 |
|---|---|---|---|---|
| OCR-000 | [需求总单](OCR-000-deeptutor-ocr.md) | open | epic | 全部实施单 |
| OCR-001 | [模型、PDF 工具与样例验证](OCR-001-qualification.md) | done | completed | 无 |
| OCR-002 | [图片多行识别 JSON 链路](OCR-002-image-document-api.md) | done | completed | 无（OCR-001 已完成） |
| OCR-003 | [Tika 图片 Markdown 链路](OCR-003-tika-image-adapter.md) | done | completed | 无（OCR-002 已完成） |
| OCR-004 | [原生文字 PDF 链路](OCR-004-native-pdf.md) | done | completed | 无（OCR-003 已完成） |
| OCR-005 | [扫描及混合 PDF 链路](OCR-005-scanned-mixed-pdf.md) | done | completed | 无（OCR-004 已完成） |
| OCR-006 | [异常与资源稳定性](OCR-006-resource-controls.md) | done | completed | 无（OCR-005 已完成） |
| OCR-007 | [Windows 可分发包](OCR-007-windows-release.md) | blocked | needs-info / ready-for-human | 代码已实施；缺干净 Win10/VM 与缺 VC 环境 |
| OCR-008 | [目标机和 DeepTutor 验收](OCR-008-deeptutor-acceptance.md) | blocked | dependency-blocked | OCR-007 |

## 状态与维护

`open` 表示父需求跟踪中；`ready` 表示前置满足可开工；`in-progress` 表示正在实施；`blocked` 表示依赖或环境未满足；`done` 只用于验收有证据通过的实施单，父单最终使用 `closed`。状态变化同时更新本表与对应正文，不自动关闭父单。

标签语义：`needs-triage` 需评估，`needs-info` 缺实际环境或资料，`ready-for-agent` 可自主执行，`ready-for-human` 需人工操作，`wontfix` 不实施；`dependency-blocked` 是额外依赖标记，`completed` 表示实施单已有验收证据。不得把尚有前置依赖的工单标为 ready-for-agent。

AFK 表示可按规格自主实施和验证；HITL 表示最终验收依赖用户环境/实际资料。HITL 不要求每一步暂停确认，先完成能独立完成的准备。工单中的“实施记录”由执行者追加实际证据，创建工单不代表执行。

OCR-001 可先使用合成资料自主验证。真实教材、目标 Win10、NAS 的结果由 OCR-008 记录；无法访问时标记 needs-info，不能虚构验收通过。正文中来源于规格的决定无需重复请求确认；选型若迫使范围或接口变化，先记录影响，再进行有必要的范围讨论。
