# 新工作流规划（Ming-Image + IndexTTS 2.5 + LM Studio）

> 目标：把 `novel-video-workflow` 从「DrawThings + Ollama + 旧 IndexTTS2 Gradio 客户端」切换到本机现有服务，并把流水线改造成**以镜头（Shot）为核心、可断点续跑、结果可复现**的新工作流。
>
> 本文档中的所有「实测」均于 2026-12-21 在本机（Apple M4 Max / 36GB / macOS arm64）验证过。

---

## 一、现状诊断：为什么现在跑不起来

### 1. 三个外部服务全部对不上

| 环节 | 代码现状 | 实际环境 | 结论 |
|---|---|---|---|
| 图像生成 | `pkg/tools/drawthings/client.go` 调 DrawThings `POST /sdapi/v1/txt2img`，地址硬编码 `http://localhost:7861`，模型写死 `flux_2_klein_4b_q6p.ckpt`，采样器 `DPM++ 2M Trailing` | DrawThings 不再使用；改为 `/Users/apple/code/UI` 的 `sd-server`（stable-diffusion.cpp，Ming-Image 0.2 Design + Ling-Mini-2.0 文本编码器） | 需要新写 `mingimage` 客户端 |
| 提示词生成 | `pkg/tools/drawthings/ollama_client.go` 调 Ollama `POST /api/generate`，默认 `http://localhost:11434`，模型 `qwen3:4b` | LM Studio 本地服务，OpenAI 兼容接口 `POST /v1/chat/completions`（`http://127.0.0.1:1234`），模型 `Z-Image-Engineer-V6 Q4_K_S` | 需要新写 `lmstudio` 客户端（保留 Ollama 作为可切换后端） |
| TTS | `pkg/tools/indextts2/client.go` 走旧版 Gradio 协议：`/gradio_api/predict`（`fn_index: 9`）、`/gradio_api/queue/join` | `/Users/apple/code/ai/index-tts` 的 `webui.py` 是 Gradio 5.45，`gen_button.click(gen_single, ...)` 没有设置 `api_name`，旧 `predict/fn_index` 协议已不适用；且模型加载在 MPS 上约 16–20s | 旧客户端不可用，改用 IndexTTS 自带 CLI（`indextts2 synth` / `indextts2 batch`） |

### 2. 启动即失败：自检把 MCP 服务挡在门外

`main.go` 的 `runSelfCheck()` 依次检查 Ollama(11434)、DrawThings(7861)、IndexTTS2(7860)、Aegisub 脚本、参考音频；**任意一个不可用就直接 `return`，MCP 服务不会启动**。当前 Ollama/DrawThings 都不存在，所以「起不来」。

### 3. 端口冲突（必须注意）

- LM Studio 服务已占用 **1234**（`lms status` → `Server: ON (port: 1234)`；`127.0.0.1:1234` 正在 LISTEN）。
- `/Users/apple/code/UI` 的 `start-studio.sh` 默认 `PORT=1234`，直接启动会撞端口。
- 实测：`PORT=1235 ./scripts/start-studio.sh` 可正常启动；`POST http://127.0.0.1:1235/sdapi/v1/txt2img` 返回 A1111 格式。

> **约定：LM Studio 固定 1234，Ming-Image sd-server 固定 1235，IndexTTS 不需要常驻端口（CLI 调用）。**

### 4. LM Studio 模型尚未就绪

- `Z-Image-Engineer-V6.Q4_K_S.gguf`（2.38GB）已下载完成，位于 `~/.cache/mradermacher/Z-Image-Engineer-V6-GGUF/`。
- 但 `lms ls` 目前只列出 `text-embedding-nomic-embed-text-v1.5`，`/v1/models` 也只有 embedding 模型 —— 该 gguf 还没被导入 LM Studio 的模型目录 / 未加载。
- **前置动作**：在 LM Studio 中导入/加载 `Z-Image-Engineer-V6.Q4_K_S.gguf`（或把文件放到 LM Studio models 目录后 `lms load`），`/v1/models` 能看到它之后提示词阶段才能跑。

### 5. 其他硬编码点（改造时要一并清理）

- `pkg/workflow/processor.go:58-61`：`http://localhost:7860`、`drawthings.NewChapterImageGenerator(logger)`
- `pkg/tools/drawthings/chapter_image_generator.go:41-42`：`localhost:7861` + `localhost:11434` + `qwen3:4b`
- `pkg/mcp/handler.go:211/304/373/442/736/804` 等多处 `localhost:7860` / `localhost:7861`
- `main.go:187/202/212`：自检地址

---

## 二、实测验证过的服务能力（新工作流的地基）

### 1. Ming-Image sd-server

启动（仓库已提供 `./scripts/sdserver/download-models.sh` 与 `./scripts/sdserver/start-sdserver.sh`，等价于下面的 sd-server 命令）：

```bash
sd-server --listen-ip 127.0.0.1 --listen-port 1235 \
  --model-dir models \
  --diffusion-model models/checkpoints/Ming-Image-0.2-Design-Q4_K_M.gguf \
  --llm models/checkpoints/Ming-Image-0.2-Ling-Mini-2.0-Q4_K_M.gguf \
  --vae models/checkpoints/ming_image_vae_bf16.safetensors \
  --tokenizer models/tokenizer/tokenizer.json \
  --output-dir outputs --backend vae=cpu --threads 12
```

| 接口 | 用途 | 实测 |
|---|---|---|
| `GET /sdcpp/v1/capabilities` | 健康检查（含 defaults 结构） | 200，返回 `current_mode: img_gen` 等 |
| `POST /sdapi/v1/txt2img` | **同步**生成，A1111 兼容 | 200；返回 `{images:[base64 png], parameters, info}`；512×896、11 步、cfg 1.0、seed 42 → **62.6s** |
| `POST /sdcpp/v1/img_gen` + `GET /sdcpp/v1/jobs/{id}` | 异步任务 + `progress.stage`（loading/conditioning/sampling/vae_decode/encoding） | README 有示例，适合接 Web 进度条 |
| `GET /` | 托管 `studio/index.html` 工作室页面 | 可用 |

推荐生成参数（UI 项目验证过的 Ming-Image 实践）：`scheduler=discrete`、`sample_method=euler`、`sample_steps=11`、`flow_shift=6`、`cfg=1.0`；尺寸必须是 **16 的倍数**。
注意：**CFG=1 时负向提示词基本无效**，约束（不要文字/水印/多余肢体）要写进正向提示词；Ming-Image 文字渲染能力强，画插图时要明确「画面中不要出现任何文字/字幕/logo」。

### 2. IndexTTS 2.5（/Users/apple/code/ai/index-tts）

已修好并验证：MPS 加载约 16–20s，`IndexTTS2.infer(..., lang="zh")` 正常出 wav（4.42s 音频首跑 31.9s，含预热）。

自带的稳定非交互入口（`indextts/cli_v2.py`，`uv run` 在项目目录下执行）：

```bash
# 单条
uv run indextts2 synth --text-file narration.txt --voice assets/ref_audio/ref.m4a --output out.wav
# 批量（一次加载模型，JSONL 每行一个任务；字段：text/text_file, voice, output, emotion_audio, emotion_text, emotion_vector, emotion_weight）
uv run indextts2 batch --batch-file chapter_01/tasks.jsonl --output-dir chapter_01/audio
```

> 性能提醒：本机 MPS 首次推理 RTF≈7（31.9s 出 4.42s 音频），批量复用模型后单条会快一些，但整章仍是分钟级。**每镜头旁白控制在 20–40 字**能显著缩短单条耗时并提高分镜密度。

### 3. LM Studio（OpenAI 兼容）

- `GET http://127.0.0.1:1234/v1/models` → 列出已加载模型 id
- `POST http://127.0.0.1:1234/v1/chat/completions`，`model` 用 `/v1/models` 返回的 id（即 `Z-Image-Engineer-V6` 对应的条目），`messages:[{role:"system"},{role:"user"}]`，可加 `temperature/top_p/max_tokens/response_format`。
- Z-Image-Engineer 是「提示词工程师」微调模型：输入中文剧情片段 + 风格要求，输出可直接喂给 Z-Image / Ming-Image 的高质量绘图提示词。新工作流让它**一次输出整章分镜 JSON**（镜头列表 + 每镜头的绘图 prompt），而不是每段调一次。

### 4. 其它现有资产

- 章节拆分 `pkg/tools/file`、剪映草稿 `pkg/capcut`、`pkg/tools/video` 保留。
- Aegisub 字幕不再是必需：新流程按每个镜头 wav 的实测时长直接生成 SRT（更准、零外部依赖）；Aegisub 降级为可选。

---

## 三、新工作流设计

### 核心变化：从「段落图片 + 整章音频 + 猜字幕」改为「以镜头 Shot 为原子单位」

```
小说 txt
  │  S1 章节拆分（保留 file tool）
  ▼
chapter_XX/content.txt + chapter.json
  │  S2 分镜规划（LM Studio: Z-Image-Engineer）
  ▼
storyboard.json  —— shots[]: {id, narration(旁白), image_prompt, negative, seed, emotion, duration_hint}
  │            │
  │ S3 配音     │ S4 生图
  │ IndexTTS   │ sd-server :1235 (Ming-Image)
  │ batch CLI  │ /sdcpp/v1/img_gen 异步 + 轮询
  ▼            ▼
audio/shot_001.wav ...   images/shot_001.png ...
  │            │
  └─────┬──────┘
        ▼  S5 时间轴 & 字幕（按 wav 实测时长拼 SRT）
  chapter_XX.srt + timeline.json
        ▼  S6 合成
  chapter_XX.mp4 (ffmpeg: 1080×1920, 30fps, Ken Burns, 音频, 字幕)  + 剪映草稿（capcut）
```

### 各阶段说明

**S0 自检（不阻塞启动）**
`runSelfCheck` 改为「报告 + 降级」：LM Studio `/v1/models` 是否含目标模型、sd-server `:1235/sdcpp/v1/capabilities` 是否 200、`uv` 与 `index-tts` 目录是否存在、ffmpeg 是否可用。缺失时打印清晰提示并只禁用相关阶段，不再直接退出。

**S1 章节拆分**
沿用现有实现；输出目录规范为 `output/<小说>/chapter_XX/`，附 `chapter.json`（序号、标题、字数、预计时长）。

**S2 分镜规划（LLM）**
- 输入：章节全文 + 项目级「风格圣经」（可自动生成一次：时代背景、画风、主角外观锚点、色调；后续每章复用，保证全片风格统一）+ 目标镜头数（默认按字数：约每 60–100 字 1 镜，限制 6–20 镜）。
- 输出严格 JSON（schema 约束 + 解析失败自动重试/修复）：
  ```json
  {"style_prefix":"...", "shots":[{"id":1,"narration":"...","image_prompt":"...","negative":"...","seed":123,"emotion":"紧张"}]}
  ```
- 每个 `image_prompt` 由模型按「主体 + 环境 + 构图/镜头 + 光线 + 色调 + 风格」生成；`style_prefix` 统一追加，保证跨镜头一致。
- 支持「先审后画」：生成 `storyboard.json` 后可人工改，再 `--from-json` 继续后续阶段（不重复调 LLM）。

**S3 配音（IndexTTS 2.5）**
- 为整章生成 `tasks.jsonl`（每镜头一行：`text=narration`、`voice=参考音频`、`output=audio/shot_XXX.wav`、可选情绪字段），一次 `uv run indextts2 batch` 跑完，避免反复加载模型。
- 每个 shot wav 用 ffprobe 取时长；镜头间插入固定静音（如 250ms）。

**S4 生图（Ming-Image sd-server :1235）**
- 每个 shot 一条请求：`prompt = style_prefix + image_prompt + 正向约束（无文字/无水印/竖构图…）`。
- 尺寸（16 倍数，9:16）：草稿 `768×1344`（快，先定版式），成品 `1088×1920` 或 `1152×2048`。
- 参数：`steps=11, flow_shift=6, cfg=1.0, sampler=euler, scheduler=discrete, seed` 固定（manifest 记录，可复现）。
- 默认走异步 `/sdcpp/v1/img_gen` + 轮询 `/sdcpp/v1/jobs/{id}`（把 `progress.stage` 广播给 Web 控制台）；失败重试 2 次；**并发 = 1**（sd-server 单队列）。

**S5 时间轴 & 字幕**
按 shot 顺序累计 `wav 时长 + 间隔` 生成 SRT（每镜一条，可再按标点拆行），同时输出 `timeline.json` 供视频合成和剪映草稿使用。

**S6 合成导出**
- ffmpeg：每张图按对应时长 + Ken Burns 缓慢缩放 → 拼接音频 → 1080×1920 30fps h264 + 字幕 → `chapter_XX.mp4`。
- 保留 `pkg/capcut` 生成剪映草稿（输入目录结构保持兼容）。

### 断点续跑与可恢复性（重要改进）

每个章节目录维护 `manifest.json`：记录每个阶段的参数、耗时、产物路径与校验（文件存在 + 非空 + 关键参数 hash）。重跑时：
- 已完成且参数未变的阶段/镜头**自动跳过**；
- 单镜头失败不影响其它镜头，`--retry-failed` 只补失败的；
- `--force` 全量重做；`--from S3` / `--to S4` 支持分段执行。
- 命令行与 MCP 工具都暴露这些开关。

---

## 四、代码改造方案

### 1. 配置（config.yaml）统一收口

```yaml
services:
  lmstudio:
    base_url: "http://127.0.0.1:1234"
    model: "z-image-engineer-v6"      # 以 /v1/models 返回 id 为准
    timeout_seconds: 300
    temperature: 0.7
  mingimage:
    base_url: "http://127.0.0.1:1235" # 注意不是 1234（LM Studio 占用）
    mode: "async"                      # async(/sdcpp/v1/img_gen) | sync(/sdapi/v1/txt2img)
    draft_size: "768x1344"
    final_size: "1088x1920"
    steps: 11
    flow_shift: 6
    cfg_scale: 1.0
    sampler: "euler"
    scheduler: "discrete"
  indextts:
    project_dir: "/Users/apple/code/ai/index-tts"
    uv_bin: "uv"
    model_dir: "checkpoints"
    reference_audio: "./assets/ref_audio/ref.m4a"
    lang: "zh"
pipeline:
  shots_per_100_chars: 1
  min_shots: 6
  max_shots: 20
  silence_ms: 250
```

`drawthings` / `ollama` 配置保留，通过 `image.engine: mingimage|drawthings`、`llm.provider: lmstudio|ollama` 切换（legacy 回退）。

### 2. 新增/重写的包

| 包 | 内容 |
|---|---|
| `pkg/tools/mingimage` | `Client`：`Health()`、`Txt2Img()`（同步）、`SubmitJob()/WaitJob()`（异步 + 进度回调）、`SaveImage()`；实现统一接口 `ImageEngine{Generate(req) (path, meta, error)}` |
| `pkg/tools/lmstudio` | `Client`：`ListModels()`、`Chat(messages, opts)`；JSON 提取/修复工具；`GenerateStoryboard()`、`GenerateStyleBible()` |
| `pkg/tools/indextts2` | 新增 `CLIRunner`：写 `tasks.jsonl` → `exec uv run indextts2 batch --batch-file ... --output-dir ...`，解析产物；旧 Gradio client 保留但标记 deprecated |
| `pkg/pipeline` | `Stage` 接口、`Manifest`、`RunChapter(opts)`；S1–S6 编排、断点续跑、进度广播（复用 `pkg/broadcast`） |
| `pkg/tools/subtitle`（新） | 基于 wav 时长生成 SRT / timeline |
| `pkg/mcp/handler.go` | 新增 `run_chapter_pipeline` 工具（参数：chapter_dir、from_stage、to_stage、force、size 等）；旧图片/TTS 工具内部改为委托新引擎，工具名保持兼容 |
| `main.go` | 自检改为报告式；地址全部从配置读取 |

### 3. 保留与降级

- `pkg/tools/drawthings`：保留（legacy 后端），不再作为默认。
- `pkg/tools/aegisub`：保留为可选字幕方案。
- `cmd/web_server` + `templates`：保持可用；后续可加「运行新流水线 / 查看 manifest 进度」入口。
- `db.sqlite` 中的提示词模板：新流程可继续读取 `StyleAddon / NegativePrompt / SystemPrompt` 作为可选风格来源。

---

## 五、分期实施计划

| 阶段 | 内容 | 验收标准 |
|---|---|---|
| **P0 基础设施** | config 重构；`lmstudio`、`mingimage`、`indextts2` CLI runner；自检改造；冒烟脚本 | 给定一段文字 → LM Studio 出提示词 → sd-server 出图 → IndexTTS 出 wav，全部单步跑通 |
| **P1 新流水线** | `pkg/pipeline` + manifest + 断点续跑 + 分镜 JSON + `run_chapter_pipeline` MCP 工具 | 一章小说从头到尾产出 `storyboard.json / audio/ / images/ / .srt`，中断后重跑能跳过已完成项 |
| **P2 合成与界面** | ffmpeg 合成 mp4 + 剪映草稿 + Web 控制台进度/重试按钮 | 一章输出可直接播放的竖屏 mp4 + 剪映草稿 |
| **P3 清理** | legacy 默认值切换、README/架构文档更新、旧硬编码清理 | `go build ./...` 通过，文档与新流程一致 |

---

## 六、风险与对策

| 风险 | 说明 | 对策 |
|---|---|---|
| **内存压力** | sd-server 文本编码器 ~12GB + DiT ~4GB 常驻；IndexTTS ~8GB；LM Studio ~2.4GB；机器 36GB | 阶段串行；sd-server 用完可停（`stop-studio.sh`）；不要与其它大应用并行 |
| **速度** | 实测 Ming-Image 512×896 11 步 ≈ 62s/张；IndexTTS MPS RTF 偏高 | 先低分辨率草稿定分镜再出成品；TTS 用 batch 一次加载；控制每镜旁白 20–40 字；并发=1 |
| **LM Studio 模型未导入** | `lms ls` 尚无 Z-Image-Engineer | 实施前先在 LM Studio 导入并加载；代码里启动时检查并给出明确报错 |
| **端口冲突** | sd-server 默认 1234 与 LM Studio 冲突 | 统一 1235，写入 config 与启动脚本 |
| **CFG=1 负向词无效** | Ming-Image 的推荐参数是 cfg 1.0 | 约束写进正向提示词；negative 仅记录不依赖 |
| **提示词模型输出不稳定** | 小模型可能输出非严格 JSON | schema 约束 + 提取/修复 + 重试 + 回退模板 |
| **旧 MCP 工具兼容** | Web 控制台/外部调用方依赖旧工具名 | 保留工具名，内部切换实现；新增工具独立命名 |

---

## 七、需要确认的决策

1. **实施范围**：先做 P0+P1（最小可跑通的新流水线），还是一次性做到 P2（含 mp4 合成与 Web 进度）？
2. **TTS 接入方式**：IndexTTS CLI `batch`（推荐，一次加载整章合成）/ 修 Gradio webui 客户端 / 在 index-tts 里加一个常驻 HTTP 服务？
3. **旧 DrawThings / Ollama 代码**：保留为可切换的 legacy 后端（推荐），还是直接删除？

> 已确认：**P0+P1**、**IndexTTS CLI 批量**、**旧代码保留为 legacy 可切换**。

---

## 八、实施记录（2026-12-21）

### 环境修复（实施前）

- **LM Studio 模型目录**：`~/.lmstudio/settings.json` 的 `downloadsFolder` 原为 `/Users/apple/.cache`（文件数 > 7000，LM Studio 索引失败，导致 `lms ls` 看不到任何模型）。已把 `Z-Image-Engineer-V6.Q4_K_S.gguf` 移到 `~/.lmstudio/models/mradermacher/Z-Image-Engineer-V6-GGUF/`，把 `downloadsFolder` 改为 `/Users/apple/.lmstudio/models` 并重启 LM Studio；之后模型 id 为 `z-image-engineer-v6`（已自动加载，`/v1/chat/completions` 实测 ~4–10s 返回）。
- **Ming-Image sd-server**：端口 1235 启动，`/sdapi/v1/txt2img`（512×896 约 63s）与 `/sdcpp/v1/img_gen` 异步任务（768×1344 约 110–130s/张）均实测通过。

### IndexTTS 2.5 接入方式调整（重要）

- 上游 `indextts2 synth/batch`（`indextts/cli_v2.py`）固定 `from indextts.infer_v2 import IndexTTS2`，即 **IndexTTS-2 代码 + 2.5 权重**，输出语速异常（26 字仅 2.2s）、音质不对；且 v2 不支持 `lang`。
- 新增批量脚本（原在作者本机 index-tts 项目，现已随本仓库分发到 `scripts/index_tts/batch_synth_v25.py`，支持 `--project-dir`）：按同一 JSONL 格式驱动 `indextts.infer_v2_5.IndexTTS2`，支持 `lang`、`emotion_audio/emotion_text/emotion_vector/emotion_weight`、`duration_factor`、`max_text_tokens_per_segment`，一次加载模型批量合成。实测 26 字 → 7.5s 音频（RTF≈4.9，36.7s），语速正常。
- Go 端 `pkg/tools/indextts2/cli.go` 改为调用该脚本；S3 的 params hash 带 `indextts2.5-batch-v1`，旧的 v2 产物会被判定失效并重做。
- CLI 校验所需的 `checkpoints/bpe.model` 已从 ModelScope `IndexTeam/IndexTTS-2` 补下（476KB），仅影响上游 CLI 的 `check`；新脚本不依赖它。

### 分镜方案调整：sb-v5 混合方案（重要）

- Z-Image-Engineer-V6 是面向文生图提示词的微调模型：**单段中文场景 → 英文提示词** 质量高且快（约 1.5–2s/条），但要求它一次性输出整章分镜 JSON 时容易退化（重复 `A\nA...`、把思考过程当答案、或 JSON 缺字段）；提示词里要求它写「画风前缀」也会产生幻觉（把男性主角写成女性）。
- 因此 S2 改为混合方案：
  1. Go 侧 `segmentNarration` 按句子切分（句数不足时把最长句按逗号对半拆），用动态规划均衡成目标镜头数；旁白**逐字取自原文**，开头章节标题行（如 `第2章`）自动剔除。目标镜头数 = 字数/100 × `images_per_100_chars`（默认 1.8，夹在 `min_shots`=6 与 `max_shots`=24 之间）。
  2. `buildStylePrefix` 依据 `style_hint` 关键词与正文中「他/她」频次确定统一英文画风前缀（含主角性别锚点），不再让模型自由发挥。
  3. 逐镜头调用 LM Studio 生成英文 `image_prompt`（带前情一句与主角性别提示，80~120 词），并校验：纯英文、长度 ≥180 字符、不得复述画风前缀/元描述，不合格自动重试 3 次。
- 实测 476 字章节：9 个镜头（平均约 50 字/镜），S2 总耗时约 18–21s；旁白全部为中文原句，提示词质量与角色性别一致。
- 提示词版本升为 `sb-v7`，S2 的 params hash 同时包含密度配置，修改 `config.yaml` 的密度或 `-shots` 会自动重做 S2。
- **单幅画面约束（重要坑）**：Ming-Image 的 `cfg=1` 时负向词无效，若在**正向**提示词/后缀里写 `no collage, no split screen, no multiple panels, single frame, 9:16 vertical composition` 等词，模型反而会把否定词当正向概念，输出「三格竖排拼图」。实测：提示词只保留场景描述 + 中文后缀「竖构图，9:16，电影感画面，画面中不要出现任何文字…」时输出单幅完整画面。因此 `buildStylePrefix` 与 `prompt_suffix` 不写这些英文否定词，画幅交给 `width/height`；只在给 LM Studio 的中文指令里要求「只描述一个连续画面（单一镜头）」，并在 `validateImagePrompt` 中拒绝含 `collage / split screen / storyboard / 多个镜头视角` 的提示词。

### 配音串行与分镜密度

- `pkg/pipeline/lock.go`：`acquireLock("indextts", 30min)` 在 `$TMPDIR/nvw-indextts.lock` 用 `O_CREATE|O_EXCL` 建锁，记录 pid，持锁进程不存在时自动清理陈旧锁；S3 在调用 IndexTTS batch 前获取、结束后释放。已加单元测试 `lock_test.go`（互斥超时、陈旧锁清理）。
- `config.yaml` / `config.Default()`：`images_per_100_chars: 1.8`、`min_shots: 6`、`max_shots: 24`（原 1.0 左右 → 约 55 字/镜，单段音频从 ~20s 缩短到 ~12–16s）。

### 已实现文件

- `pkg/config/config.go`：加载 `config.yaml`（`services.*` / `pipeline.*`），同步全局 viper。
- `pkg/tools/lmstudio/client.go`：`/v1/models` 健康检查、`/v1/chat/completions`。
- `pkg/tools/mingimage/client.go`：`/sdcpp/v1/img_gen` 异步 + 轮询（带 stage 进度、取消）、`/sdapi/v1/txt2img` 同步回退、PNG 保存。
- `pkg/tools/indextts2/cli.go`：调用仓库自带 `scripts/index_tts/batch_synth_v25.py` 的封装。
- `pkg/tools/subtitle/subtitle.go`：WAV 时长解析、时间轴、SRT（按标点折行）。
- `pkg/pipeline/*`：S1–S5、`manifest.json` 断点续跑、分镜 JSON 校验（中文旁白约束 + 重试修复）、长章节分块。
- `cmd/pipeline/main.go`：命令行入口。
- `pkg/mcp/pipeline_tool.go`：MCP 工具 `run_chapter_pipeline`。
- `main.go`：自检改为报告式（不再因旧服务缺失阻塞启动）。

### 实测性能参考（M4 Max / 36GB）

| 阶段 | 耗时 |
|---|---|
| S2 分镜（sb-v5：确定性切分 + 9 次 LM Studio 提示词生成，476 字章节） | 约 18–21s |
| S3 配音（IndexTTS 2.5 batch，1 镜头 26 字） | 加载 14s + 推理 37s |
| S4 生图（Ming-Image 768×1344，11 步） | 约 110–130s/张 |
| S5 字幕 | <1s |

### 后续补充（2026-12-21 晚）：低分辨率、数据库、剪映导出、Web 实时进度

- **生图分辨率下调**：`draft_size` 768x1344 → **512x896**（实测约 57s/张），`final_size` 1088x1920 → **768x1344**（约 110s/张）。测试建议 `-shots 3` 只跑 1~3 个镜头。
- **S6_database 记录数据库**：清理默认 `db.sqlite` 的 projects/chapters/scenes 业务数据（保留 prompt_templates/configurations 系统预设，原库备份为 `db.sqlite.bak-*`）；新流水线 S6 按旧项目结构写入：`Project(小说名) → Chapter(章节标题) → Scene(每镜头一条)`，字段沿用 legacy（description/prompt/segmentation_info/original_text/image_url/audio_url/sort/status/workflow_details/draw_things_* 等），并修正旧数据 `chapter_id=0` 的问题。
- **S7_jianying 剪映导出**：新增 `pkg/capcut/timeline_export.go`，基于 `timeline.json` 生成草稿：每个镜头独立图片片段（按下一镜头起点无缝衔接）与音频片段（实测 wav 时长）、字幕轨、辅助 json；草稿输出到 `<章节目录>/jianying/<项目名>/`，并复制到剪映草稿目录、更新 `root_meta_info.json`（备份原文件，按本机剪映 3.4.1 的 `all_draft_store` 格式合并）。不再依赖 ffprobe。实测 3 镜头/9 镜头草稿均被本机剪映（VideoFusion 3.4.1）识别并转换（生成 draft_cover.jpg / draft_meta_info.json）。**注意：安装时若剪映正在运行且打开着同名草稿，剪映会把旧草稿回写覆盖，建议先关闭剪映再执行 S7。**
- **Web 实时进度**：新增 `/api/pipeline/chapters|run|status|jobs` 与前端「新工作流」页签（`templates/js/pipeline.js`），展示 7 个阶段状态、镜头配音/生图徽标与实时日志；WebSocket 推送 + 2s 轮询 manifest。
- **LM Studio**：`max_tokens` 4096 → 512，避免模型偶发退化时长时间生成 4096 token 才触发重试。

### 后续修复（2026-12-21 晚）：剪映素材丢失 & 启动崩溃

- **剪映草稿「图片和音频全部丢失，只有字幕在」**：根因是剪映（VideoFusion）启用了 App Sandbox（entitlements 仅含 `com.apple.security.assets.movies.read-write` 与用户选择文件），无法读取 `/Users/apple/code/...` 下的流水线输出目录；而此前 S7 安装只复制了草稿目录，`draft_info.json` 的 `materials.videos/audios[].path` 与 `draft_agency_config.json` 的 `marterials[].source_path` 仍指向导出目录。字幕是内嵌文本素材，所以只剩字幕可见。
  - 修复：`pkg/capcut/timeline_export.go` 新增 `relocateDraftPaths`，`installDraftToJianying` 复制完成后把草稿目录内 json 的素材路径统一重写到剪映草稿目录（`~/Movies/.../com.lveditor.draft/<项目名>/images|audio/...`）。单测 `TestRelocateDraftPaths` 覆盖。
  - 已用 `-from S7 -to S7` 重新生成并安装 `幽灵客栈_第2章`（9 镜头 / 111.6s），18 个素材路径全部落在剪映草稿目录内且文件存在；旧的重复草稿 `幽灵客栈_第2章_完整版` 已移到废纸篓并从 `root_meta_info.json` 移除。
- **`main.go` 启动崩溃 / 8080 占用**：8080 是被旧的测试进程占用；停掉后重新启动又暴露出 `数据库迁移失败: index idx_scenes_deleted_at already exists`——`main.go` 同时启动 MCP 与 Web 两个 goroutine（Web 内 `loadToolsList` 还会再建一次），三处并发调用 `InitDatabaseFromConfig` → GORM `AutoMigrate` 竞态建索引。修复：`pkg/database/db.go` 的 `InitDB` 加互斥锁 + 同路径幂等复用 + 限制 SQLite 单连接 + 对 `already exists`/`database is locked` 重试 3 次（单测 `TestInitDBConcurrent`）；`webServerMain` 在 MCP 初始化失败时给出明确 fatal 而不是空指针 panic。实测启动成功、`GET /api/pipeline/chapters` 返回 200。
- 自检中的 `ffmpeg 未找到` 仅为警告，不影响 S1–S7。

### 控制台前端重构（2026-12-21 晚，配合新工作流）

- **移除**：MCP 工具页签（`templates/js/tools.js`）、legacy 章节管理页（`sceneManagement.js`，其调用的 `/api/scenes?chapter_id=` 与 `ImagePath` 字段本就不存在）、仪表板「一键出片」（走旧 DrawThings/Ollama 工作流）、上传页「处理上传的文件夹」（旧 `/api/process-folder`）、旧设置页（风格模板/图像宽高/质量/线程数对新流水线无效）。`fileManager.js` 中夹带的 tools/settings/upload 重复代码（含第二个 `switchTab` 与 `window.onload`）一并清理。
- **新增后端接口**（`cmd/web_server/pipeline_api.go`）：`GET /api/pipeline/health`（LM Studio / Ming-Image / IndexTTS / ffmpeg 并发健康检查，4s 超时）、`GET /api/pipeline/config`（只读返回当前 config.yaml 生效配置）、`GET /api/pipeline/records`（数据库项目→章节→场景，素材路径转 `/files/output/...` URL，附 `out_dir` 供重装剪映）、`POST /api/pipeline/jianying`（基于已有 `timeline.json` 重新导出并安装剪映草稿，不重跑生图/配音）。`GET /api/pipeline/status` 增加 job_id 失效时按 out_dir 回退读取 manifest；`POST /api/pipeline/run` 相对 `output_dir` 默认相对 `output/`，且同一时间只允许一个运行中任务。
- **前端新结构**（`templates/index.html` + `js/common.js`、`dashboard.js`、`pipeline.js`、`records.js`、`settings.js`、`fileManager.js`、`upload.js`）：仪表板（服务状态/统计/最近任务/快捷入口，30s 自动刷新健康）、新工作流（健康胶囊、输出目录/风格/跳过数据库、总进度条、7 阶段卡片、镜头缩略图与音频播放、结果卡片含重新导入剪映、最近任务切换查看）、成片记录（数据库查看器）、上传小说（上传后一键跳转新工作流）、文件管理（清理重复代码、单文件上传、章节「重新导入剪映」）、系统设置（只读配置展示）、使用教程（重写为新工作流内容）。修复 `pipelineShots` 元素 ID 冲突（输入框改名 `pipelineShotCount`）；Tab 切换支持 `data-tab` + URL hash 深链并自动滚回顶部；全局日志控制台过滤 `pipeline:*` 消息避免与新工作流页日志重复；`ffmpeg` 在健康检查中按「可选」黄色标识。

### 控制台视觉：青绿国潮主题 v3（2026-12-21 晚）

- **配色**：按用户提供的国潮青绿山水插画取色——薄荷/青绿（#cff9e1、#a0ddb4、#55d7be、#5fbca2）、暖橘/珊瑚（#e6bb91、#ff9f88、#e8755f）、米白（#f6fff9）。整体从暗色改为明亮浅色玻璃卡片（`.glass-effect` 白 70% + 青绿描边），全局用 `!important` 覆盖 Tailwind 的 `text-white/gray/blue/...`、`bg-black/bg-white/bg-gray-800`、表单控件与按钮渐变到深青墨色/青绿/珊瑚体系；模态遮罩的 `bg-opacity-50/90` 保持深色不受影响。
- **背景**：`assets/bg-qinglv.jpg`（1536×1024，约 595KB）——以用户截图作参考图由生图模型重绘的国潮青绿山水插画：层叠青山、祥云、暖橘落日、亭台瀑布、仙鹤、荷叶水波与珊瑚花枝，中央留白便于叠加卡片；`.ly-bg` 固定层 + 缓慢呼吸/雾动动画（`prefers-reduced-motion` 静止）。旧的 SVG 程序化背景（bg-liuyan / 手绘 SVG）已删除。
- **标题**：沿用原版 `.ai-gradient-text` 的 45° 多色流动渐变（`background-size:400% 400%` + `gradient-shift` 关键帧，9s 循环），色标换成截图色板（珊瑚→暖橘→金→青绿→薄荷→玫瑰），叠加魏碑艺术字 `Weibei SC`、白色描边阴影、朱砂小印「小说」（轻微浮动）、双色笔触下划线。
- **其他**：导航页签、页脚、右侧卷轴二维码挂件统一浅色青绿玻璃；`templates/index.html` 增加内联 SVG favicon（消除 `/favicon.ico` 404）；移动端 ≤640px 标题自适应，375px 无溢出。
- **排障记录**：用户本机 8080 上的旧 IDE 调试进程（`__debug_b` PID 55991，旧二进制）缺少 `/api/pipeline/health|config|records` 路由导致前端接口 404，已结束旧进程并用最新构建重启 8080；实测全部 `/api/pipeline/*` 与 `/api/files/*` 返回 200，各页签无控制台报错（仅 Tailwind CDN 生产提示警告）。
- **移除 ffmpeg 依赖**：新工作流 S1–S7 不调用 ffmpeg/ffprobe（仅 legacy `pkg/capcut/capcut_generator.go` 仍用 ffprobe），已从 `main.go` 自检、`/api/pipeline/health` 健康检查、Web 教程与 README 中移除 ffmpeg 检查项，不再出现「ffmpeg 未找到」提示；未来若做 mp4 合成再按需安装。
- **仓库整理**：删除并忽略大视频（`assets/m1~m6.mp4`、`幽灵客栈_chapter_07.mov`，约 193MB，已移入废纸篓），新增 `.gitignore` 忽略视频、`output/`、`db.sqlite*`、构建产物与调试二进制；README.md 按新工作流整体重写。

### 开源可运行性：依赖服务自包含（2026-12-21 晚）

- **问题**：README 与教程原先写着作者本机私有路径（`/Users/apple/code/UI` 的 `start-studio.sh`、`tools/batch_synth_v25.py`），外部使用者克隆仓库后既没有这些脚本，也不知道 sd-server 的模型从哪里来、IndexTTS 2.5 权重怎么装。
- **仓库自带脚本**（`scripts/`）：
  - `scripts/index_tts/batch_synth_v25.py`：IndexTTS 2.5 JSONL 批量合成脚本（驱动 `indextts.infer_v2_5`），新增 `--project-dir`，由 `pkg/tools/indextts2/cli.go` 以 `uv run python <脚本> --project-dir <index-tts> --batch-file ... --model-dir ... --lang zh --force` 调用（cwd 为 index-tts 项目根，uv 自动用其虚拟环境），无需把脚本复制进上游项目。
  - `scripts/sdserver/download-models.sh`：从 `hf-mirror.com`（可用 `HF_ENDPOINT` 切换官方源）下载 Ming-Image 0.2 Design 的 4 个模型文件到 `./models`（可用 `SD_MODEL_DIR` 自定义），带断点续传、文件大小与 SHA256 校验。
  - `scripts/sdserver/start-sdserver.sh`：查找 `sd-server`（`SD_SERVER_BIN` / `./bin/sd-server` / PATH），校验 4 个模型后以正确参数启动在 `127.0.0.1:1235`（可用 `PORT`/`HOST`/`SD_THREADS`/`VAE_BACKEND` 覆盖）。
  - `scripts/check-env.sh`：只读环境自检（Go、uv、LM Studio、sd-server、4 个模型、index-tts 项目/权重/批量脚本、参考音频），失败项给出修复命令。
- **配置**：`pkg/config/config.go` 新增 `services.indextts.script_path`（默认 `scripts/index_tts/batch_synth_v25.py`）与 `project_dir` 默认 `~/index-tts`；支持同目录 `config.local.yaml` 深度合并覆盖（已 `.gitignore`）与 `~`/环境变量路径展开；`CLIRunner.resolveScript` 依次在 cwd、可执行文件目录及上级目录解析相对脚本路径；`Health` 明确提示缺失项（项目目录、权重 `checkpoints/config.yaml`、批量脚本、uv）。
- **文档/界面**：README 新增「安装依赖服务（从零开始）」完整步骤（LM Studio、sd-server 二进制与模型、IndexTTS 2.5 克隆/`uv sync --all-extras`（含 macOS pyproject 调整）/权重下载、`config.local.yaml` 示例、`check-env.sh` 自检）；Web 教程页与 `/api/pipeline/health` 的 hint 改为通用命令，去除所有私有路径。

### 彻底移除 Ollama / DrawThings 等 legacy 功能（2026-12-21 晚）

- **背景**：启动自检仍打印 `[legacy] Ollama / DrawThings / Aegisub`，MCP 注册了 9 个工具（8 个旧工具 + 1 个新流水线工具），且 `pkg/mcp`、`cmd/web_server` 中仍保留大量旧 DrawThings/Ollama 代码；同时 `pkg/capcut` 旧生成器依赖 ffprobe 导致测试失败。
- **删除的包与文件**：`cmd/ollama_mcp_bridge`、`pkg/tools/drawthings`、`pkg/tools/aegisub`、`pkg/tools/image`、`pkg/tools/video`、`pkg/tools/file`、`pkg/tools/indextts2/client.go`（旧 Gradio 客户端）、`pkg/workflow`、`pkg/api`、`pkg/utils`、`pkg/mcp/adapter.go`、`pkg/capcut/capcut_generator.go(.bak)/_test.go`、`generate_logo.sh`、`SYSTEM_ARCHITECTURE.md`、`USER_GUIDE.md`。
- **重写**：`main.go` 自检只保留 LM Studio / Ming-Image / IndexTTS 2.5 / 参考音频；`pkg/mcp` 只保留 `run_chapter_pipeline` 一个工具（MCP tools registered tool_count=1，且只注册一次）；`cmd/web_server/web_server.go` 只保留页面、WebSocket、`/api/pipeline/*` 与 `/api/files/*`，文件管理接口拆到 `cmd/web_server/file_api.go`；`pkg/capcut/helpers.go` 保留剪映草稿所需的 `copyFile` / `createVirtualStore` 等辅助函数。
- **配置与数据库**：`config.yaml` 删除 drawthings / ollama / indextts2 / tts / image / video / subtitle 等 legacy 段；`Scene` 模型里 `OllamaRequest/OllamaResponse/DrawThingsConfig/DrawThingsResult` 改名为 `PromptRequest/PromptResponse/ImageConfig/ImageResult`，通过 `gorm:"column:..."` 保留旧列名，兼容已有 `db.sqlite`。
- **Logo**：`logo.png` 换成青绿国潮圆形徽章（书页化青山、祥云、胶片飘带与播放键、珊瑚落日），与 Web 背景 `assets/bg-qinglv.jpg` 统一；README 引用改为相对路径 `logo.png`。

### 尚未完成（P2 及以后）

- ffmpeg 合成竖屏 mp4（当前环境未安装 ffmpeg/ffprobe；剪映草稿已接入新时间轴，可在剪映内直接导出视频）。
- Web 控制台的新流水线入口与进度展示（目前通过 CLI / MCP 工具触发，进度经 `pkg/broadcast` 广播）。

