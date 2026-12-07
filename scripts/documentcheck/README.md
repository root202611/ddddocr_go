# OCR-001 可重复验证工具

本目录是选型/参考工具，不由服务端调用，不新增业务接口。完整质量报告的入口是 Go CLI；Python 负责参考预后处理与 PDF 探测，Go 使用当前项目 DLL 对真实检测/识别输入做独立原生重放。

参考识别组件会创建未使用的可视化对象；工具显式指向本机 Windows 的 `Fonts/msyh.ttc`（与固定样例字体来源一致），避免其隐式下载额外字体。该字体不参与模型推理，也不作为服务端分发文件。

在项目根目录执行。所需 Go 1.25、GCC/CGO、Windows x64、当前项目兼容的 `onnxruntime.dll`；Python 3.8 x64 和依赖版本见 requirements。使用独立 Python 环境时设置 `OCR_CHECK_PYTHON` 为其 python.exe，不覆盖全局配置。

```powershell
python -m pip install -r scripts/documentcheck/requirements.txt
python scripts/documentcheck/prepare_models.py
python scripts/documentcheck/prepare_pdf.py
python scripts/documentcheck/generate_fixtures.py --verify
$env:GOTOOLCHAIN = 'auto'
$env:GOSUMDB = 'sum.golang.org'
$env:CGO_ENABLED = '1'
$env:GOFLAGS = '-buildvcs=false -ldflags=-linkmode=internal'
go run ./cmd/documentcheck --manifest testdata/document/manifest.json --report docs/deeptutor-ocr-qualification.md
```

这些环境变量只影响当前进程环境。`-linkmode=internal` 与原打包脚本一致；本机默认外部链接曾产生无法启动的服务 EXE，不将该产物当测试通过。不要降低 `go.mod` 的版本或关闭 SHA 校验来绕过错误。

已有可信本机模型可以用 `prepare_models.py --from-dir D:/path/to/models` 按内容哈希复用，名称不是验证依据。未下载到的文件必须失败，不允许自动使用另一组模型。工具和模型大文件均被 Git 忽略；模型、工具缺失或输出目录不可写时验证返回非零。

本机下载的 Poppler 保持 `tools/poppler/Library` 与 `tools/poppler/share` 布局。prepare_pdf 仅复现固定原始 ZIP 的执行依赖，不代表完成再分发；原 ZIP 缺少部分 conda notices，分发处理见 [PDF 证据](../../docs/deeptutor-ocr-pdf-backend.md)。下载/解包临时副本使用系统临时盘，避免在项目盘保留双份。

推荐预留项目盘至少 1 GiB 空间，以及系统临时盘/Go 缓存空间。本轮 D 盘不足造成过无效张量写入，已排除该运行。`.cache/documentcheck/probes` 仅保留本轮真实 float32 数据，后续运行会覆盖；不是版本化验收素材。标准报告输出为同名 Markdown + JSON，`passed=true` 需要 Python 全集门槛与 Go 原生重放同时通过，不能仅检查报告文件存在。

测试命令：

```powershell
python -m unittest discover -s scripts/documentcheck -p 'test_*.py' -v
go test ./...
```

真实 PDF 集成测试依赖 pinned Poppler、固定样例及 pypdf；若被跳过不能作为验收通过。CER 测试保留 Unicode、大小写、英文空格和标点，只去换行并做 NFC。PNG/JPEG 及 PDF 参考在生成前写定，不依 OCR 结果修改。

若需重新生成合成数据，执行 `python scripts/documentcheck/generate_fixtures.py`，随后重跑完整资格验证。AES 加密文件有随机盐，重新生成会改变该文件和 manifest 哈希；固定数据本身可直接复用，日常验证使用 --verify，不应每次重生成。

旧服务基线可单独重现：

```powershell
go build -ldflags '-linkmode internal' -o .cache/documentcheck/legacy-server.exe ./cmd/server
python scripts/documentcheck/capture_legacy.py
```

CLI 源码、参考预后处理和模型约定见 [模型契约](../../docs/deeptutor-ocr-model-contract.md)；最终目标机/NAS 验收仍由 OCR-007、OCR-008 完成。
