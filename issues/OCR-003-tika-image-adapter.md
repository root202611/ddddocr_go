# OCR-003 打通 DeepTutor Tika 图片 Markdown 链路

状态：ready。优先级：P1。标签：ready-for-agent。执行类型：AFK。日期：2026-12-07。

## Parent

[OCR-000](OCR-000-deeptutor-ocr.md)，覆盖 US-01、US-03、US-04、US-05。

## What to build

新增 `/version` 和原始字节 `PUT /tika`，复用文档服务输出纯 UTF-8 Markdown，形成 DeepTutor 可调用的图片链路。明确只实现协议子集，不宣称是完整 Tika。此阶段 PDF 暂返回 415，最终范围随后扩展。

中文文件名使用标准 Content-Disposition 解析；无文件名仍按魔数识别。文件名不作为临时路径。版本接口结合文档服务就绪状态，成功版本标识固定为 4.0.0-ocr-api。具体协议及错误码见 [规格](../docs/deeptutor-ocr-spec.md)。

## Acceptance criteria

- [ ] 就绪时 `/version` 返回 200 版本文本，禁用或依赖未就绪返回 503。
- [ ] `/tika` 接收原始 PNG/JPEG 字节，输出 text/markdown; charset=utf-8，无 JSON/BOM。
- [ ] 与 JSON 接口使用同一结果，文本、顺序、段落一致；原始符号不误变 Markdown 结构。
- [ ] RFC 5987 中文文件名、无文件名、伪装扩展名及损坏输入测试通过。
- [ ] 空请求、超限、忙碌和解析失败映射真实非 2xx，响应不泄露本机路径。
- [ ] 针对固定的 v1.7.5 调用形态完成本地协议测试，不声称已通过 NAS 实际验收。

## Blocked by

无；前置 [OCR-002](OCR-002-image-document-api.md) 已完成图片链路及本机验证。后续基于同一文档服务扩展，不复制模型推理流程。

## 实施记录

尚未执行；实际验证入口见实施计划 Task 3。
