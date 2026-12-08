# OCR-001 固定模型与后续实现约定

日期：2026-12-07。依据：[真实验证报告](deeptutor-ocr-qualification.md)、[完整机器结果](deeptutor-ocr-qualification.json)。此约定供 OCR-002 起实施使用，不代表文档 API 已实现。

## 1. 选型结论与候选对比

首期选择 **PP-OCRv5 mobile 检测 + PP-OCRv5 mobile 中英文识别 + ppocrv5_dict.txt**；PDF 后端选择 **Poppler Windows 26.09.0-0**，不使用多后端自动回退。无需方向分类模型，首期不承诺整页横置或倒置。模型固定到发布版本和 SHA-256，不追随 latest。

| 候选 | 本次实际结果 | 决策 |
|---|---|---|
| PP-OCRv4 mobile det/rec，原始框直接识别 | 11 图、7 PDF；1727 字符、26 编辑，整体 CER 1.5055%；混排单页 12.6582%，标点行被拆框 | 不通过；保留 [原始失败结果](deeptutor-ocr-mobile-baseline.json) |
| PP-OCRv4 det + v4 server rec，同一行框先合并 | 部分运行 clear_chinese/english/grayscale/jpeg/transparent/标点通过，但 mixed 仍失败；已观察单图约 30 至 35 秒 | 提前淘汰；未完成整套测试，不声称获得整体 CER 或公平完整性能基准 |
| PP-OCRv5 mobile det/rec，同一行框先合并 | 18 个案例全部通过；1727 字符、12 编辑，整体 CER 0.6948%，最差页面 6.6667%，行序/页序/故障门槛通过 | 作为 OCR-002 的固定组合 |

候选比较同时包含模型和明确记录的行框合并改进，不声称这是单一变量模型学术对照。固定参考文本没有依据 OCR 输出修改。一次 v5 初试因 D 盘不足导致张量文件写入失败，该运行无效，释放本轮临时空间后完整重跑；不能把执行失败后的不完整统计当准确率结果。

第一轮 OCRv4 机器结果仅作为文本与错误证据，其临时张量不会保留用于后续重放。最终报告中的 Go native replay 才是本次实际原生兼容验证证据。

## 2. 资源与来源

机器可读固定清单：[resources.json](../scripts/documentcheck/resources.json)。模型二进制位于被 Git 忽略的 `models/document/`，不能从 Git 源码推断已携带运行模型。

| 资源 | 字节数 | SHA-256 |
|---|---:|---|
| ch_PP-OCRv5_mobile_det.onnx | 4819576 | `4d97c44a20d30a81aad087d6a396b08f786c4635742afc391f6621f5c6ae78ae` |
| ch_PP-OCRv5_rec_mobile_infer.onnx | 16631306 | `5825fc7ebf84ae7a412be049820b4d86d77620f204a041697b0494669b1742c5` |
| ppocrv5_dict.txt | 74012 | `d1979e9f794c464c0d2e0b70a7fe14dd978e9dc644c0e71f14158cdf8342af1b` |

模型 URL、固定版本以及模型预期哈希来自 [RapidOCR v3.4.2 发布清单](https://github.com/RapidAI/RapidOCR/blob/v3.4.2/python/rapidocr/default_models.yaml)，模型文件托管于其中指定的 ModelScope v3.4.0 路径。字典来源也固定为同版 ModelScope；实际字典逐行内容与已验证识别模型的 `character` 元数据完全一致，共 18383 项。

RapidOCR 实现与 PaddleOCR 模型分发声明为 Apache-2.0，参见 [RapidOCR LICENSE](https://github.com/RapidAI/RapidOCR/blob/v3.4.2/LICENSE)、[模型许可证声明](https://github.com/RapidAI/RapidOCR/blob/main/python/MODEL_LICENSES.md)。发布包需保存相应版本的许可证和来源；本轮仅做本机选型，不将模型或大型工具包提交 Git。

## 3. 张量、预处理与解码

两个模型的 ONNX 默认域 opset 均为 **14**。真实 Python 参考使用 ORT 1.19.2；Go 使用 `onnxruntime_go v1.28.0` 与项目当前的 **ORT 1.25.0** DLL。两种运行时不能混为一谈；实际输入重放的形状、最大数值偏差、DLL 哈希见自动报告。

| 模型 | 输入 | 输出 |
|---|---|---|
| det | `x`，float32 NCHW，`[N,3,H,W]` | `fetch_name_0`，float32 `[N,1,H,W]` 概率图；shape 由实际输出读取 |
| rec | `x`，float32 `[N,3,48,W]` | `fetch_name_0`，float32 `[N,T,18385]`；不得猜测 T 或预分配旧模型 int64 输出 |

本次验证采用 RapidOCR v3.4.2 对应组件，源码参见 [检测预后处理](https://github.com/RapidAI/RapidOCR/blob/v3.4.2/python/rapidocr/ch_ppocr_det/utils.py)、[识别缩放](https://github.com/RapidAI/RapidOCR/blob/v3.4.2/python/rapidocr/ch_ppocr_rec/main.py)、[CTC 解码](https://github.com/RapidAI/RapidOCR/blob/v3.4.2/python/rapidocr/ch_ppocr_rec/utils.py)。后续 Go 实现必须用同样样例比较输出，不能仅复制参数后宣称等价。

1. PIL 校正 EXIF，透明图先合成到白色，再转为 **BGR**。不得在 Go 里擅自改成 RGB 顺序。
2. det 短边不足 736 时等比放大，长宽各 round 到 32 的倍数；不作归一化以外的灰度/对比度增强。每通道 `(value/255 - 0.5)/0.5`，HWC 转 CHW，float32。
3. DB 概率阈值 0.3、框评分阈值 0.5，最多 1000 轮廓，fast 评分；2x2 膨胀，unclip ratio=1.6，短边筛选按参考组件执行，再映射回原图。
4. 框排序沿参考单栏顺序。同一基线碎框的垂直重叠/较小框高度 >=0.7，水平间距 <=3 倍较小框高度时合并，使用所有原顶点的最小外接旋转矩形；不依据预期答案增补边界。输出按 TL/TR/BR/BL 排列，透视裁剪。
5. rec 高度 48，batch=6；批内按宽高比排序，批宽 `int(48*max(320/48, batch_max_ratio))`；实际缩放宽 `min(ceil(48*ratio), batch_width)`。BGR、`(value/255-0.5)/0.5`、CHW，右侧填充归一化值 0，不是额外填充原始黑像素后再归一化。
6. CTC 每时间步 argmax；先去相邻重复，再去 blank=0。外部字典 18383 项位于索引 1 至 18383，追加空格索引 18384；不可套用 v4 的 6625 类字典。单行 score 为保留时间步最大输出概率的平均值，参考实现先逐字符 round 到 5 位，再平均并 round 到 5 位。检测分数不混入识别 score。

模型仍可能漏掉中英文交界空格、引号，或混淆全半角标点、I/l；所有这些差异都计入 CER，未被“去空格/标点规范化”隐藏。后续应继续保留真实分数，不能将高分解释为绝对正确。

本轮 blank 判定：白底合成后 `min(R,G,B)<245` 的像素占比 <=0.00001；首期仅保证固定空白样例。生产实现仍需测试浅字/微小文字误判。短边放大可能造成极长图片的张量增大，OCR-002 必须在分配前依据最终张量尺寸做资源检查；本轮大图上限及合成数据不代表已验证任意长截图。

## 4. PDF 后端与部署

详见 [PDF 后端证据](deeptutor-ocr-pdf-backend.md)。Go 后续通过参数数组调用 `pdfinfo`、`pdftotext`、`pdfimages`、`pdftoppm`，无需将 Python 参考实现作为服务运行依赖。200 DPI，按页处理；原生有效且无栅格图则抽字，扫描/混合页整页渲染且丢弃原抽字结果，避免重复。空白页保留。

Poppler ZIP、工具哈希、DLL 依赖及许可证出处已经记录。Poppler GPL 和第三方依赖的许可不能用打包仓库的 MIT 替代；再分发的许可证、对应源码等落实及干净目标机验证属于 OCR-007，不在本轮声称完成。

PDF 适配器本轮仅供资格测试：单次子进程限制 30 秒，渲染前/后像素限制 2500 万。文档级 240 秒、20 页、32 MiB 文件、48 MiB 请求、256 MiB 临时总量、单任务无队列仍需在业务实现中落地，本轮不改变已批准的上限。

## 5. 本机证据与未覆盖事项

本机 CPU i5-1135G7，Windows 10 19044，约 32 GiB RAM。参考流程使用 2 个 intra-op、1 个 inter-op 线程；18 个案例中 2 个故障案例不参与 CER。报告含逐页全文/行序、失败原因、模型元数据和 Python 进程内存。CPU 型号来自实际系统查询，运行耗时和内存以本轮报告为准，不能外推 N150。

已保存 [旧服务基线](deeptutor-ocr-legacy-baseline.json)，使用当前源码单独编译、启动独立回环端口，验证健康、验证码上传和缺参行为。文件与 multipart Base64 均返回 code=200、字符串 data。发现原服务对于 application/x-www-form-urlencoded Base64 当前会返回 400（FormFile 的 multipart 校验），该事实保留在基线中；本轮没有改变它，也不将其误写为可用能力。

以上为 OCR-001 完成时的选型快照。当时尚未完成生产 Go 检测/图像/CTC/PDF 业务实现、新 HTTP 接口、真实教材质量、另一台干净 Win10、50 文档稳定性与 NAS DeepTutor 知识库验收，不影响 OCR-001 本机合成样例选型验收。

OCR-002 的 Go 图片链路、接口启用方式、与参考实现的边界差异及最新实测结果见 [图片文档接口](deeptutor-ocr-image-api.md)。PDF、Tika、可分发包和外部环境验收仍按后续工单执行；不要把本节历史快照当成当前功能状态。

后续阶段入口：[OCR-003 Tika 图片协议](deeptutor-ocr-tika-image-api.md)、[OCR-004 原生文字 PDF](deeptutor-ocr-native-pdf-api.md)。扫描/混合 PDF、可分发包及外部验收仍独立推进。

OCR-005 的当前扫描/混合 PDF 实现与独立 auto/force 实测见 [最新接口说明](deeptutor-ocr-scanned-pdf-api.md)，继续使用本契约固定的模型/字典/预后处理，不将后续质量数字与不同样本总体直接比较。
