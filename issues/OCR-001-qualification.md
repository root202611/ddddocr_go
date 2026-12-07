# OCR-001 验证模型、PDF 后端并建立固定验收集

状态：done。优先级：P1。标签：completed。执行类型：AFK。日期：2026-12-07。

## Parent

[OCR-000](OCR-000-deeptutor-ocr.md)，覆盖 US-01、US-02、US-05 的实施前提。

## What to build

交付可运行的选型验证链路：输入固定图片/PDF，经真实候选模型与 PDF 后端得到文字、页数、性能和质量报告。固定一组可在 Win10 x64 CPU 使用的匹配检测/中英文识别模型、字典和一个 PDF 后端，供后续实现复用。

按 [规格](../docs/deeptutor-ocr-spec.md) 的样例和 CER 规则创建参考文本。报告给出每个资源的版本、下载地址、SHA-256、许可证、分发依赖、张量形状、归一化、解码与置信度规则；PDF 后端必须验证文字抽取、栅格检查、尺寸页数和渲染，不仅证明能打开文件。未经验证的文件名不能作为选型结论。

具体文件及 CLI 入口见 [计划 Task 1](../docs/deeptutor-ocr-implementation-plan.md#task-1--ocr-001选型和固定验收集)。缺模型/工具需明确失败。可先用合成样例，实际教材质量与目标机最终验收留给 OCR-008，不将缺外部资料标为已经通过。

## Acceptance criteria

- [x] 选定模型/字典与 PDF 后端，来源、版本、哈希、许可证和部署约束已记录。
- [x] 真实 ORT 推理通过；检测框、配套字典、CTC 输出及置信度规则可复现。
- [x] PDF 后端完成中英文原生文字、扫描、混合、空白、加密、损坏样例验证。
- [x] 至少 10 张图片、6 份 PDF 有参考内容/页序及来源，故障样例与质量样例区分。
- [x] 质量验证命令和 CER 报告可复现，支持继续实施的候选达到规格门槛。
- [x] qualification 报告有实际机器、耗时、内存及失败记录，并给下游固定具体参数。
- [x] 新配置硬上限若需因证据调整，已同步规格、计划与工单。

## Blocked by

无。原先模型/PDF 选型前置条件在本机验证通过；不以其他机器、真实教材或 NAS 未验证为本单已通过这些外部验收的证据。

## 实施记录

执行日期：2026-12-07，分支 `feat/ocr-001-qualification`。最终规格复核与代码质量复核均通过，工单已完成，OCR-002 的前置依赖解除。现有业务 Go 文件、旧接口及打包脚本未修改。

固定选择：PP-OCRv5 mobile det/rec、18383 项字典，两个模型 opset 14；PDF 使用 Poppler Windows 26.09.0-0。候选淘汰过程和实际输出见 [模型契约](../docs/deeptutor-ocr-model-contract.md)、[完整报告](../docs/deeptutor-ocr-qualification.md)、[机器结果](../docs/deeptutor-ocr-qualification.json)。

本机 Windows 10 19044、i5-1135G7、4 核 8 线程、约 32 GiB RAM。固定数据 11 张图片、7 份 PDF；其中加密和损坏 2 个故障案例不计 CER，共 20 个有效参考页（含图片页/空白页）、1727 个参考字符、12 次编辑。总体 CER 0.6948%，最差页面 6.6667%，行序/页序及 fault gate 全部通过。参考流程全集约 26.19 秒；具体单例耗时和 Python 进程内存见报告，不视为生产或低功耗目标机性能承诺。

Python 参考 ORT=1.19.2；Go `onnxruntime_go v1.28.0` 使用项目 DLL ORT=1.25.0，重放真实 det/rec 输入，输出 shape 完全一致；最大绝对偏差分别约 5.36e-7、0，满足 atol/rtol=0.001。Go 还独立核对 manifest 哈希、完整案例/页数、故障码并重算 Unicode CER/行序，拒绝漏项或篡改统计。

实际执行（Go 命令环境仅设置在当前进程：GOTOOLCHAIN=auto、GOSUMDB=sum.golang.org、CGO_ENABLED=1、GOFLAGS=-buildvcs=false -ldflags=-linkmode=internal）：

```powershell
python scripts/documentcheck/prepare_models.py
python scripts/documentcheck/prepare_pdf.py
python scripts/documentcheck/generate_fixtures.py --verify
go run ./cmd/documentcheck --manifest testdata/document/manifest.json --report docs/deeptutor-ocr-qualification.md
python -m unittest discover -s scripts/documentcheck -p 'test_*.py' -q
go test ./...
go vet ./cmd/documentcheck
```

上述验证均退出 0；Python 29 项测试无跳过，Go 套件与 vet 通过。缺配置的真实 CLI 负向测试退出 1，生成 passed=false 报告，不复用旧成功结果。Poppler 561 个发行文件的哈希清单及四工具启动检查通过，缺 DLL/损坏数据/篡改清单有回归测试。

旧源码经独立端口真实运行，保存了 OCR 文件/multipart Base64 成功、健康、滑块成功与错误响应的 [基线](../docs/deeptutor-ocr-legacy-baseline.json)。记录原服务对 urlencoded Base64 返回 400 的既有行为，本单未修复或改变。

模型/PDF 工具准备与固定参数已回填规格和计划；原有资源硬上限未调整。模型和工具大文件被 Git 忽略，可按 [说明](../scripts/documentcheck/README.md) 重现。D 盘不足曾导致一次无效张量写入，已将本轮生成的临时 EXE/淘汰候选移到系统临时盘，排除该次结果后完整重跑通过。

未验收：真实教材、干净目标 Win10、50 文档稳定性、NAS DeepTutor；分别留给 OCR-006 至 OCR-008。本单不新增生产接口，也不自动关闭父需求或提交/推送 Git。
