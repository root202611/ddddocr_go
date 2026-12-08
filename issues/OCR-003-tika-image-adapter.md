# OCR-003 打通 DeepTutor Tika 图片 Markdown 链路

状态：done。优先级：P1。标签：completed。执行类型：AFK。日期：2026-12-07，完成：2026-12-08。

## Parent

[OCR-000](OCR-000-deeptutor-ocr.md)，覆盖 US-01、US-03、US-04、US-05。

## What to build

新增 `/version` 和原始字节 `PUT /tika`，复用文档服务输出纯 UTF-8 Markdown，形成 DeepTutor 可调用的图片链路。明确只实现协议子集，不宣称是完整 Tika。此阶段 PDF 暂返回 415，最终范围随后扩展。

中文文件名使用标准 Content-Disposition 解析；无文件名仍按魔数识别。文件名不作为临时路径。版本接口结合文档服务就绪状态，成功版本标识固定为 4.0.0-ocr-api。具体协议及错误码见 [规格](../docs/deeptutor-ocr-spec.md)。

## Acceptance criteria

- [x] 就绪时 `/version` 返回 200 版本文本，禁用或依赖未就绪返回 503。
- [x] `/tika` 接收原始 PNG/JPEG 字节，输出 text/markdown; charset=utf-8，无 JSON/BOM。
- [x] 与 JSON 接口使用同一结果，文本、顺序、段落一致；原始符号不误变 Markdown 结构。
- [x] RFC 5987 中文文件名、无文件名、伪装扩展名及损坏输入测试通过。
- [x] 空请求、超限、忙碌和解析失败映射真实非 2xx，响应不泄露本机路径。
- [x] 针对固定的 v1.7.5 调用形态完成本地协议测试，不声称已通过 NAS 实际验收。

## Blocked by

无；前置 [OCR-002](OCR-002-image-document-api.md) 已完成图片链路及本机验证。后续基于同一文档服务扩展，不复制模型推理流程。

## 实施记录

2026-12-08 完成并通过用户审核，用户已授权提交。前置 OCR-002 以 `37d0302f236f05ee0746782d3bdaa1243f903c94` 提交并推送远程 main；本单开发分支为 `feat/ocr-003-tika-image`。

新增 `tika_handler.go` 和协议/元数据测试；路由增加 GET `/version`、PUT `/tika`。抽取两种文档入口共用的任务/上传/写入/错误处理，不复制推理流程，不改变旧接口成功结构。版本检查不占 OCR 名额；Tika 与 JSON 共用服务、预算和并发池。服务器记录错误分类和解包原因链，响应仍为安全通用信息。

实际验证命令（进程级 Go/GCC 设置及启用方式见 [说明](../docs/deeptutor-ocr-tika-image-api.md)）：

- `go test ./... -count=1`、`go vet ./...`：退出 0，纯逻辑、旧接口及新协议检查通过。
- `go test -tags document_integration ./internal/... -count=1`：退出 0，真实模型 JSON/Tika Markdown 逐字一致，原有图片质量/取消/共享会话测试仍通过。
- `go test -race -tags document_integration ./internal/... -count=1`：使用本机 GCC 15.2 外部链接，退出 0；普通与原生模型并发检查通过。
- `python -B scripts/documentcheck/smoke_tika_image.py`：最终连续两次退出 0；每次默认禁用、坏模型、启用三配置共 177 项检查通过。版本状态 503/503/200；8 个 PNG/JPEG 上传变体逐字匹配 JSON Markdown。两方向的上传占位均使另一入口 429/Retry-After，而忙碌期间版本仍 200。PDF 415、空输入 400、损坏 PNG 422、GIF 415 均为安全纯文本，见 [实际报告](../docs/deeptutor-ocr-tika-image-smoke.json)。无客户端重试，自有隐藏进程及临时目录均清理。
- 旧 `smoke_image_api.py` 的版本预期随新路由更新，重测退出 0；该次输出写入自有 C 盘临时报告并清理，保留已提交的 OCR-002 历史机器报告不变。原验证工具 29 项 Python 单元测试退出 0。

TDD 证据：新协议测试先因路由 404 失败后通过；内部原因日志测试先因日志为空失败，补齐解包原因链后通过。真实 TCP 测试覆盖停滞上传 504、提前拒绝的完整纯文本响应和 Windows 先发后读客户端；上下文取消可中断上传，原生工作返回前不提前释放名额。规格及代码质量独立复核通过。

定向回归命令 `go test ./internal/http/handler -run 'TestTika|TestVersion|TestDocumentRejectedTCP|TestDocumentRejectedSlowTCP|TestDocumentSlowTCP|TestDocumentResponseWrite|TestDocumentTCPKeepAlive' -count=10` 退出 0，覆盖新协议与原 JSON 的传输保护。

限制：只证明本机图片链路及所给 DeepTutor v1.7.5 协议形态，不是实际 NAS/知识库、完整 Tika、PDF、干净 Win10 包或 50 文档稳定性验收。完整范围继续由 OCR-004 至 OCR-008 交付。
