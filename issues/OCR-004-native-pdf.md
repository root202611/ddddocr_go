# OCR-004 支持原生文字 PDF 的完整解析链路

状态：ready。优先级：P1。标签：ready-for-agent。执行类型：AFK。日期：2026-12-07。

## Parent

[OCR-000](OCR-000-deeptutor-ocr.md)，覆盖 US-02、US-03、US-05。

## What to build

通过选定 PDF 后端，让 JSON 与 Tika 两种入口完整处理有效文字层、无栅格图的单栏 PDF。保留中文、英文空格、页序和空白页。后端同时检查页数、尺寸、文字质量及栅格内容，为扫描识别选择提供可靠依据。

此阶段需 OCR 的 PDF 整份返回 422，不输出部分页；加密/损坏文件明确失败。PDF 后端遵守请求期限、独立临时目录、大小和取消约定，不能拼接文件名到 shell。最终契约见 [规格](../docs/deeptutor-ocr-spec.md)。

## Acceptance criteria

- [ ] 两个入口可处理多页原生中英文 PDF，分页与参考文件一致，不漏页。
- [ ] 原生页 method=text_layer，行 score=null，可选 box=null，像素空间与页面尺寸按规格说明。
- [ ] Markdown 包含所有 Page N，空白页保留；英文空格和段落不被破坏。
- [ ] 扫描/栅格混合页被正确识别为需 OCR，阶段性整份 422，不误报全文成功。
- [ ] 页数/尺寸超限、加密、损坏、工具缺失/失败有对应状态，失败清理临时目录。
- [ ] PDF 后端替身测试和真实 PDF 工具集成测试均有执行证据。

## Blocked by

无；前置 [OCR-003](OCR-003-tika-image-adapter.md) 已完成图片协议链路。实施时使用 OCR-001 固定的 PDF 后端。

## 实施记录

尚未执行；实际验证入口见实施计划 Task 4。
