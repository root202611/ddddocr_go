# OCR-003 DeepTutor Tika 图片接口

日期：2026-12-08。范围：DeepTutor v1.7.5 已提供的调用形态，PNG/JPEG 图片协议子集。不等同完整 Apache Tika，不含 PDF、Office 或 NAS 实际知识库验收。

阶段更新：本页为 OCR-003 图片交付说明；该阶段已审核并以 `51716c4` 提交远程 main。OCR-004 的原生 PDF 行为及新增 PDF 后端配置见 [PDF 说明](deeptutor-ocr-native-pdf-api.md)，不再把当前所有 PDF 请求视为 415。本页 177 项进程报告保留为已提交的阶段快照。

OCR-005 的扫描/混合 PDF、auto/force 策略和同页去重说明见 [最新 PDF 接口](deeptutor-ocr-scanned-pdf-api.md)。版本标识和 Tika 原始字节协议保持不变。

## 启用

沿用 [图片 JSON 接口](deeptutor-ocr-image-api.md) 的模型准备和环境变量：默认关闭，需设置 `OCR_DOCUMENT_ENABLED=true` 以及配套的 `OCR_DET_MODEL_PATH`、`OCR_REC_MODEL_PATH`、`OCR_KEYS_PATH`；OCR-004 起还需 `OCR_PDF_BACKEND_PATH`。仍是同一个 Go 服务、同一组 PP-OCRv5 模型和同一个文档任务并发池，不需要启动第二个 OCR 进程，也不调用 Python 实现推理。

调用方的服务基址使用 `http://Windows主机地址:8000`，不是 `/ocr/document`。下面先用回环地址做本机检查；NAS 到 Windows 的网络、防火墙、代理及实际 DeepTutor 版本差异留给后续联调确认。

## 版本检查

```powershell
curl.exe -i 'http://127.0.0.1:8000/version'
```

就绪时 HTTP 200，`Content-Type: text/plain; charset=utf-8`，响应体严格为 `4.0.0-ocr-api`，不包 JSON、不带 BOM。这是适配协议标识，不是 Apache Tika 产品版本。

默认禁用、配置/模型失败或服务关闭时返回 503 纯文本。任务正在处理、并发名额已满不等于未就绪，`/version` 仍返回 200；不会为版本检查抢占 OCR 任务名额。原 `/health` 契约不变。

## 原始图片上传

```powershell
curl.exe -i -X PUT 'http://127.0.0.1:8000/tika' `
  -H 'Content-Type: application/octet-stream' `
  -H 'Accept: text/plain' `
  -H "Content-Disposition: attachment; filename*=UTF-8''%E4%B8%AD%E6%96%87.png" `
  --data-binary '@testdata/document/images/mixed.png'
```

请求体是图片原始字节，不能用 `-F`，也不是 Base64 或 JSON。可不提供 Content-Disposition；提供时按 MIME 标准解析普通 `filename` 和 RFC 5987 `filename*`，扩展文件名优先。格式错误返回 400。文件名只用作元数据，不作为临时路径或文件类型依据；无文件名仍可识别，PNG 命名为 `.pdf` 仍按 PNG 处理，PDF 命名为 `.png` 仍返回 415。

成功响应为 HTTP 200、`Content-Type: text/markdown; charset=utf-8`。响应体就是与同一图片 `/ocr/document` 的 `data.markdown` 完全一致的 UTF-8 Markdown，无 JSON 包装、BOM 或额外的状态文字。当前固定一页，含 `## Page 1`，保留文字行序、段落和英文空格；原始 Markdown 控制符按共享服务规则转义。真正空白图片也保留页标题，不把非空识别失败伪装成空白成功。

`/tika` 只注册 PUT。`return_boxes`、`max_pages` 等 JSON 表单参数不属于该原始字节协议；当前 `ocr_mode=auto` 由共享服务默认值提供，图片不区分 auto/force。不依据 Accept 改成 JSON，DeepTutor 可直接把成功响应写入 Markdown 文件。

## 错误与资源

| 状态 | 场景 |
|---|---|
| 400 | 空请求、Content-Disposition 格式错误 |
| 408 | 请求已取消且连接仍能写入 |
| 413 | 请求/文件、像素或推理张量超过上限 |
| 415 | PDF、GIF、TXT、Office 等非 PNG/JPEG 输入 |
| 422 | PNG/JPEG 损坏，或非空图片无有效文字 |
| 429 | JSON/Tika 共用的任务池已满，带 `Retry-After: 1` |
| 503 | 文档服务禁用或依赖未就绪 |
| 504 | 包含上传在内的任务期限已到 |
| 500 | 未预期的内部错误 |

失败均返回真实非 2xx 及 `text/plain; charset=utf-8`，不会把错误包装成成功 Markdown；响应不包含模型路径、内部堆栈或上传内容。服务器日志记录分类及错误原因链，不额外记录原图、Base64 或识别全文。

沿用 OCR-002 的 48 MiB 请求、32 MiB 文件、2500 万像素、默认 240 秒和单任务无排队保护，可通过已有配置收紧。先取得任务名额再读取正文；上传中途的任务也占名额，两种接口互相可触发 429。真实连接读期限和上下文取消生效；已经运行的原生工作返回前不提前释放名额。

推理完成后先释放计算名额，再按最多 10 秒写入成功结果。错误先在 1 秒写入期限内发送完整响应，再最多用 1 秒/48 MiB 排空剩余上传后关闭连接，避免正常 Windows 上传客户端遇到过早关闭重置，也不无限等待停滞上传。HTTP 保护仅作用于新文档路由，不改旧验证码接口期限。

## 验证入口

Go 工具链与 GCC 的进程级设置沿用 [OCR-002 说明](deeptutor-ocr-image-api.md#实现与验证)：

```powershell
go test ./internal/http/handler -run 'TestTika|TestVersion' -count=1
go test ./... -count=1
go vet ./...
go test -tags document_integration ./internal/... -count=1
go test -race -tags document_integration ./internal/... -count=1
python -B scripts/documentcheck/smoke_tika_image.py
```

不带 tag 的测试覆盖协议、UTF-8 文件名、错误映射、Markdown 一致性、限额、慢上传、取消及跨接口名额占用。带 tag 的测试执行真实模型，并对比 JSON/Tika 输出；缺模型/DLL 明确失败，不跳过。

开发用 smoke 脚本在 C 盘临时目录构建服务，启动并清理自己的隐藏进程；服务本身不依赖 Python。它按禁用、坏模型、正常启用三种配置实际发出原始字节 HTTP 请求，对比 PNG/JPEG Markdown、版本和共享并发，证据见 [进程报告](deeptutor-ocr-tika-image-smoke.json)。完整命令结果及剩余限制写入 [OCR-003 工单](../issues/OCR-003-tika-image-adapter.md)。

这些证据只能证明本机合成图片和所给协议调用形态通过。真实 NAS DeepTutor Settings Test、知识库导入检索、PDF 解析、50 文档稳定性、干净 Win10 分发包等仍由 OCR-004 至 OCR-008 验收，不因本接口返回版本号而宣称完成。
