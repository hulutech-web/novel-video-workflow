<p align="center">
 <img src="logo.png" width="260" alt="小说视频工作流" />
</p>

# 小说视频工作流 (Novel Video Workflow)

一个本地运行的 AI 小说短剧生产流水线：把小说章节自动拆成分镜，逐镜头生成配音与画面，按实测音频时长生成字幕与时间轴，记录到 SQLite，并一键导出可直接在剪映中打开的草稿工程。

> 当前版本为 **新工作流（Ming-Image + IndexTTS 2.5 + LM Studio）**：以镜头（Shot）为核心、可断点续跑；旧的 DrawThings / Ollama / IndexTTS2 Gradio 方案及相关 MCP 工具已全部移除。
>
> 在线体验：<https://yadou.net>

## ✨ 核心特性

- **7 阶段可恢复流水线**：`S1 准备 → S2 分镜 → S3 配音 → S4 生图 → S5 字幕/时间轴 → S6 数据库 → S7 剪映草稿`，每个阶段、每个镜头都有状态记录，可随时中断并从断点继续。
- **本地模型全家桶**：分镜提示词用 LM Studio（`Z-Image-Engineer-V6`），生图用本地 sd-server（Ming-Image 0.2 Design），配音用 IndexTTS 2.5（声音克隆，CLI 批处理），全程不依赖云端 API。
- **混合分镜方案**：Go 侧按句子确定性切分旁白（保证中文与时长可控），再逐镜头调用 LM Studio 生成英文绘图提示词（保证画面风格一致）。
- **配音严格串行**：IndexTTS 在 Apple Silicon MPS 上较吃显存，S3 通过跨进程文件锁排队，多个任务同时跑也不会并发驱动 TTS。
- **剪映一键导入**：自动生成 `draft_info.json`、安装到剪映草稿目录并重写素材路径（适配剪映 App Sandbox），打开剪映即可看到草稿。
- **Web 控制台**：实时观察任务进度、镜头缩略图与配音、成片记录（数据库）、文件管理、服务健康检查；青绿国潮视觉主题。
- **CLI + MCP 双入口**：既可以用命令行批处理，也可以作为 MCP 工具供 AI 代理调用。

## 🧭 工作流总览

```mermaid
flowchart LR
    IN["input/小说名/chapter_xx.txt<br/>assets/ref_audio/ref.m4a"] --> S1
    subgraph Pipeline["pkg/pipeline（断点续跑 · manifest.json）"]
        S1["S1 准备章节"] --> S2["S2 分镜与提示词<br/>LM Studio"]
        S2 --> S3["S3 配音<br/>IndexTTS 2.5（串行）"]
        S3 --> S4["S4 生图<br/>Ming-Image sd-server"]
        S4 --> S5["S5 字幕与时间轴<br/>SRT + timeline.json"]
        S5 --> S6["S6 记录数据库<br/>SQLite"]
        S6 --> S7["S7 剪映草稿<br/>draft_info.json + 安装"]
    end
    S7 --> OUT["output/小说/章节/<br/>images · audio · srt · timeline · jianying/"]
    S7 --> JY["~/Movies/JianyingPro/.../com.lveditor.draft/项目名"]
```

| 阶段 | 做什么 | 关键实现 |
|---|---|---|
| S1 准备 | 读取章节 txt，规范化正文，生成 `content.txt` / `chapter.json` | `pkg/pipeline/pipeline.go` |
| S2 分镜 | 按字数切分镜头（默认约 1.8 镜/100 字，6~24 镜），逐镜头向 LM Studio 要英文提示词 | `pkg/pipeline/storyboard.go`、`pkg/tools/lmstudio` |
| S3 配音 | 每个镜头调用 IndexTTS 2.5 合成 wav，镜头间留静音间隔 | `pkg/tools/indextts2/cli.go` → 仓库自带 `scripts/index_tts/batch_synth_v25.py` |
| S4 生图 | 异步提交 sd-server 生图任务并轮询，`seed = seed_base + shot_id` 可复现 | `pkg/tools/mingimage/client.go` |
| S5 字幕 | 按实测音频时长生成 SRT 与 `timeline.json` | `pkg/tools/subtitle` |
| S6 数据库 | 按 `项目 → 章节 → 场景` 写入 SQLite（重复运行覆盖，不堆积） | `pkg/pipeline/database.go` |
| S7 剪映草稿 | 生成草稿并把素材路径重写到剪映可读目录，安装到剪映草稿箱 | `pkg/capcut/timeline_export.go` |

## 🖥️ 依赖服务总览

新工作流需要 3 个本地依赖服务。其中 **Ming-Image sd-server 的启动/模型下载脚本** 与 **IndexTTS 2.5 的批量合成脚本** 都已随本仓库分发（在 `scripts/` 下），你只需要准备模型文件与上游项目本身：

| 服务 | 默认地址 | 用途 | 本项目提供什么 | 你需要做什么 |
|---|---|---|---|---|
| **LM Studio** | `http://127.0.0.1:1234` | 分镜 / 英文提示词 | — | 安装 LM Studio，加载一个对话模型并开启本地 OpenAI 兼容服务 |
| **Ming-Image sd-server** | `http://127.0.0.1:1235` | 生图（stable-diffusion.cpp） | `scripts/sdserver/download-models.sh`（下载并校验 4 个模型）、`scripts/sdserver/start-sdserver.sh`（按正确参数启动） | 下载 `sd-server` 可执行文件放到 `./bin/sd-server`，然后运行上面两个脚本 |
| **IndexTTS 2.5** | 无端口（CLI） | 配音（声音克隆） | `scripts/index_tts/batch_synth_v25.py`（直接驱动 `infer_v2_5`，流水线自动调用，无需手动常驻） | 克隆上游 [index-tts](https://github.com/index-tts/index-tts) 项目、`uv sync` 安装依赖、下载 IndexTTS-2.5 权重 |

> 新工作流 S1–S7 全程不依赖 ffmpeg/ffprobe（镜头时长取自实测音频/时间轴，视频由剪映导出），因此自检与健康检查都不再要求安装 ffmpeg。

### 安装依赖服务（从零开始）

#### 0. 准备

- macOS（Apple Silicon，Metal），建议 32GB 内存；磁盘预留约 20GB（生图模型约 16GB，IndexTTS 权重约 4GB）
- 安装 Go 1.25+ 与 [uv](https://docs.astral.sh/uv/)：`curl -LsSf https://astral.sh/uv/install.sh | sh`
- 克隆本项目并进入项目根目录（下文所有 `./scripts/...` 命令都在项目根目录执行）：

```bash
git clone https://github.com/hulutech-web/novel-video-workflow.git
cd novel-video-workflow
```

#### 1. LM Studio（分镜 / 提示词）

1. 从 <https://lmstudio.ai> 安装 LM Studio。
2. 在模型页搜索并下载一个可用的指令模型（例如 `Z-Image-Engineer-V6`，Q4_K_S 量化即可）。
3. 在左侧 **Developer / 本地服务** 页加载该模型，点击 **Start Server**，默认监听 `http://127.0.0.1:1234`。
4. 把 `config.yaml` 中 `services.lmstudio.model` 改成 LM Studio 里显示的模型标识（用 `curl http://127.0.0.1:1234/v1/models` 可以看到准确的 `id`）。

> 任何 OpenAI 兼容的 `/v1/chat/completions` 服务都可以替代 LM Studio，改 `services.lmstudio.base_url` / `model` / `api_key` 即可。

#### 2. Ming-Image sd-server（生图）

本项目通过 [stable-diffusion.cpp](https://github.com/leejet/stable-diffusion.cpp) 的 `sd-server` 运行 **Ming-Image 0.2 Design** 模型。

**① 准备 `sd-server` 可执行文件**

从 <https://github.com/leejet/stable-diffusion.cpp/releases> 下载 macOS arm64 版本的 `sd-server`（压缩包内通常含 `sd-server` 与 `sd-cli`），放到项目内：

```bash
mkdir -p bin
# 把下载解压出来的 sd-server 复制到 bin/ 下
cp /path/to/sd-server ./bin/sd-server
chmod +x ./bin/sd-server
# macOS Gatekeeper 拦截时解除隔离属性
xattr -dr com.apple.quarantine ./bin
```

`start-sdserver.sh` 会按以下顺序查找：`SD_SERVER_BIN` 环境变量 → `./bin/sd-server` → `PATH` 中的 `sd-server` → `./sd-server`。

**② 下载 4 个模型文件（约 16GB，支持断点续传 + SHA256 校验）**

```bash
./scripts/sdserver/download-models.sh
```

默认从 `hf-mirror.com` 镜像下载到 `./models/`（已被 `.gitignore` 忽略）：

```
models/checkpoints/Ming-Image-0.2-Design-Q4_K_M.gguf         DiT 扩散模型
models/checkpoints/Ming-Image-0.2-Ling-Mini-2.0-Q4_K_M.gguf  文本编码器
models/checkpoints/ming_image_vae_bf16.safetensors           VAE
models/tokenizer/tokenizer.json                              Ling tokenizer
```

可用环境变量：`HF_ENDPOINT=https://huggingface.co`（走官方源）、`SD_MODEL_DIR=/data/models`（自定义模型目录）。

**③ 启动服务（前台运行，Ctrl+C 停止）**

```bash
./scripts/sdserver/start-sdserver.sh
# 默认监听 http://127.0.0.1:1235（1234 被 LM Studio 占用，所以不能用默认 1234）
# 验证：curl http://127.0.0.1:1235/sdcpp/v1/capabilities
```

可用环境变量：`PORT`（默认 1235）、`HOST`（默认 127.0.0.1）、`SD_MODEL_DIR`、`SD_THREADS`、`VAE_BACKEND`（默认 `cpu`，可试 `metal`）。

`config.yaml` 默认就是 `services.mingimage.mode: "async"` + `base_url: "http://127.0.0.1:1235"`，无需修改。

> **备选**：如果你更习惯 A1111 / Forge WebUI，也可以把 `services.mingimage.mode` 设为 `"sync"`、`base_url` 指向其地址（如 `http://127.0.0.1:7860`），并用 `--api` 启动 WebUI。注意 sync 模式走 `/sdapi/v1/txt2img`，不会使用上面的 sd-server 模型目录。

#### 3. IndexTTS 2.5（配音，流水线自动调用）

> 不需要手动常驻：流水线在 S3 阶段自动执行 `uv run python <本项目>/scripts/index_tts/batch_synth_v25.py --project-dir <index-tts 目录> ...`，一次加载模型合成整章，并带跨进程锁保证串行。

**① 克隆并安装上游项目**

```bash
git clone https://github.com/index-tts/index-tts.git ~/index-tts
cd ~/index-tts
# 确认代码包含 IndexTTS 2.5 推理模块（indextts/infer_v2_5.py）
uv sync --all-extras
```

> **macOS 注意事项**：上游 `pyproject.toml` 里 `gradio` 在可选依赖中、`deepspeed` / `flash-attn` / `nvidia-*` 在通用依赖中，直接 `uv sync --all-extras` 可能失败。可做两处调整：
> 1. 把 `gradio` 加入主依赖（`[project] dependencies`）；
> 2. 给 `deepspeed`、`flash-attn`、`nvidia-cuda-runtime-cu12`、`nvidia-cudnn-cu12` 加上 `; sys_platform != 'darwin'` 环境标记。
> 修改后重新 `uv sync --all-extras` 即可。

**② 下载 IndexTTS-2.5 权重到 `~/index-tts/checkpoints`**

```bash
cd ~/index-tts
# 方式一：HuggingFace（国内可加镜像）
pip install -U "huggingface_hub[cli]"
HF_ENDPOINT=https://hf-mirror.com hf download IndexTeam/IndexTTS-2.5 --local-dir=checkpoints
# 方式二：ModelScope
# modelscope download --model IndexTeam/IndexTTS-2.5 --local_dir checkpoints
```

完成后应存在 `~/index-tts/checkpoints/config.yaml` 与对应权重文件。首次运行还会自动下载 `w2v-bert-2.0` 等小模型到 `~/index-tts/checkpoints/hf_cache`，请保持网络可用（或提前按 `indextts/infer_v2_5.py` 的说明放好）。

**③ 告诉本项目 index-tts 在哪里**

`config.yaml` 默认 `services.indextts.project_dir: "~/index-tts"`；如果你克隆到了别处，推荐写到 **`config.local.yaml`**（同目录、已被 `.gitignore` 忽略，优先级高于 `config.yaml`）：

```yaml
# config.local.yaml
services:
  indextts:
    project_dir: "/你的路径/index-tts"     # 支持 ~ 与环境变量
    # script_path: "scripts/index_tts/batch_synth_v25.py"   # 一般无需修改，随仓库分发
```

#### 4. 剪映（可选，仅导出草稿需要）

安装剪映客户端即可。草稿默认安装目录：`~/Movies/JianyingPro/User Data/Projects/com.lveditor.draft/`。

#### 5. 一键自检

```bash
./scripts/check-env.sh
```

脚本会只读检查 Go、uv、LM Studio、sd-server、4 个模型文件、IndexTTS 项目/权重/批量脚本、参考音频，并给出每项失败时的修复命令；全部通过后输出「环境就绪」。Web 控制台「仪表板」顶部的服务状态与它一致（`/api/pipeline/health`）。

## 🚀 快速开始

### 1. 环境要求

- macOS（Apple Silicon，Metal），推荐 32GB 内存（16GB 可跑但生图/配音较慢）
- Go 1.25+、uv
- 已按上文「安装依赖服务」准备好 LM Studio、Ming-Image sd-server（含模型）与 IndexTTS 2.5 项目（含权重）
- 已安装剪映客户端（可选，仅 S7 导出草稿需要）

### 2. 准备输入

```bash
# 章节文本：input/<小说名>/chapter_02.txt（或目录）
mkdir -p input/幽灵客栈
cp 你的章节.txt input/幽灵客栈/chapter_02.txt

# 参考音频（音色克隆）：默认 ./assets/ref_audio/ref.m4a（仓库自带示例，可换成自己的音色样本）
```

### 3. 检查配置

编辑 `config.yaml`（见下文「配置说明」），本机私有路径建议写到 `config.local.yaml`，至少确认：

- `services.lmstudio.base_url` / `model`
- `services.mingimage.base_url` / `mode` / `draft_size` / `final_size`
- `services.indextts.project_dir`（IndexTTS 项目路径，默认 `~/index-tts`）
- `pipeline.reference_audio`（参考音频）
- `database.path`（默认 `./db.sqlite`）

### 4. 启动

```bash
# 方式 A：同时启动 Web 控制台（:8080）与 MCP 服务（推荐）
go run main.go
# 打开 http://localhost:8080

# 方式 B：命令行直接跑流水线（不需要启动 Web）
go run ./cmd/pipeline -chapter input/幽灵客栈/chapter_02 -size draft
```

> 如果启动时报 `listen tcp :8080: bind: address already in use`，说明已有旧进程占用：
> `lsof -nP -iTCP:8080 -sTCP:LISTEN` 找到 PID 后 `kill <PID>`。

## 🧪 命令行（CLI）

```bash
# 整章：草稿尺寸 512x896（约 60s/张，适合快速预览）
go run ./cmd/pipeline -chapter input/幽灵客栈/chapter_02 -size draft

# 指定镜头数 / 成品尺寸 / 输出目录 / 风格提示
go run ./cmd/pipeline -chapter input/幽灵客栈/chapter_02 -shots 8 -size final \
  -out output/幽灵客栈/chapter_02 -style "悬疑、写实电影感，统一色调，人物形象前后一致"

# 断点续跑：只补生图与字幕（已完成的阶段/镜头自动跳过）
go run ./cmd/pipeline -chapter input/幽灵客栈/chapter_02 -from S4 -to S5

# 只重做剪映草稿 / 跳过数据库
go run ./cmd/pipeline -chapter input/幽灵客栈/chapter_02 -from S7 -to S7
go run ./cmd/pipeline -chapter input/幽灵客栈/chapter_02 -no-db

# 强制重做全部
go run ./cmd/pipeline -chapter input/幽灵客栈/chapter_02 -force
```

| 参数 | 说明 |
|---|---|
| `-chapter` | 章节 txt 文件或包含 txt 的目录（必填） |
| `-out` | 输出目录，默认 `output/<小说>/<章节>` |
| `-title` | 章节标题，默认取章节名 |
| `-style` | 风格提示词，覆盖 `pipeline.style_hint` |
| `-shots` | 手动指定镜头数（默认按字数自动计算） |
| `-size` | `draft`（512x896）\| `final`（768x1344）\| `WxH` |
| `-voice` | 参考音频路径，覆盖 `pipeline.reference_audio` |
| `-from` / `-to` | 起止阶段 `S1`–`S7` |
| `-force` | 忽略已完成状态强制重做 |
| `-no-db` | 跳过 S6 数据库记录 |
| `-config` | 指定 `config.yaml` 路径 |

## 🌐 Web 控制台

访问 <http://localhost:8080>，页签包括：

![Web 控制台界面预览](assets/screenshot-dashboard.jpg)

- **仪表板**：依赖服务健康检查（LM Studio / Ming-Image / IndexTTS / 参考音频）、可处理章节数、成片记录统计、运行中任务、最近任务、快捷入口（30s 自动刷新）
- **新工作流**：章节选择、输出目录、图片尺寸、镜头数、风格提示、起止阶段、强制重做、跳过数据库；实时进度条、7 阶段状态卡片、镜头缩略图与音频试听、实时日志、结果卡片（复制路径 / 重新导入剪映）
- **成片记录**：读取数据库，按 `项目 → 章节 → 镜头` 展示缩略图、配音、提示词、时长、seed，可对章节一键「重新导入剪映」
- **上传小说**：整文件夹上传到 `input/`，完成后直接跳转新工作流
- **文件管理**：浏览 / 预览 / 上传 / 删除 `input` 与 `output`，章节目录支持「重新导入剪映」
- **系统设置**：只读展示当前生效的 `config.yaml` 与数据库路径
- **使用教程**：新工作流说明与常见问题

支持 URL hash 直达页签（如 `#pipeline`、`#records`）。

**界面主题**：青绿国潮风——背景 `assets/bg-qinglv.jpg`（薄荷/青绿国潮山水插画：层叠青山、祥云、暖橘落日、亭台飞鹤与珊瑚花枝），标题为魏碑艺术字并沿用原版 `ai-gradient-text` 的 45° 流动渐变动效，右侧为可展开的卷轴二维码挂件；≤640px 自动适配手机宽度。

**相关接口**：

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/pipeline/chapters` | 列出 `input/` 下可处理章节 |
| POST | `/api/pipeline/run` | 启动流水线任务（同一时间只允许一个运行中任务） |
| GET | `/api/pipeline/status` | 查询任务状态（`job_id` 失效时按 `out_dir` 回退读取 manifest） |
| GET | `/api/pipeline/jobs` | 本次服务启动后的任务列表 |
| GET | `/api/pipeline/health` | 并发健康检查（LM Studio / Ming-Image / IndexTTS / 参考音频） |
| GET | `/api/pipeline/config` | 只读返回当前生效配置 |
| GET | `/api/pipeline/records` | 数据库成片记录（含素材 URL 与 `out_dir`） |
| POST | `/api/pipeline/jianying` | 基于已有 `timeline.json` 重新导出并安装剪映草稿 |

## 📁 输出结构

`output/<小说>/<章节>/`：

```
content.txt            规范化后的章节正文
chapter.json           章节元数据
storyboard.json        分镜脚本（可人工修改后 -from S3 继续）
manifest.json          各阶段/镜头状态与参数指纹（断点续跑依据）
audio/shot_001.wav …   每镜头配音（IndexTTS 2.5）
images/shot_001.png …  每镜头图片（seed = seed_base + shot_id）
<章节>.srt             按实测音频时长生成的字幕
timeline.json          镜头时间轴（供剪映草稿 / 后续合成使用）
jianying/<项目名>/      剪映草稿工程（draft_info.json + images/ + audio/，可单独复制导入）
```

## 🎬 剪映草稿说明

- 草稿输出到 `output/<小说>/<章节>/jianying/<项目名>/`，并自动安装到 `~/Movies/JianyingPro/User Data/Projects/com.lveditor.draft/<项目名>/`，同时合并更新 `root_meta_info.json`（原文件备份为 `.bak`）。
- **素材路径重写**：剪映（VideoFusion）是 App Sandbox 应用，只能读取 `~/Movies` 等授权目录，无法访问项目输出目录。安装时会把 `draft_info.json` 与 `draft_agency_config.json` 里的素材路径改写到草稿目录内的 `images/`、`audio/` 副本；否则剪映里会出现「图片和音频全部丢失、只有字幕」。
- **安装前请先关闭剪映**：若剪映正打开着同名草稿，可能把旧草稿回写覆盖新安装的草稿。也可以在 Web 的「成片记录 / 文件管理」里对章节点「重新导入剪映」重新安装。
- 剪映版本以本机 `3.4.1` 的 `all_draft_store` 格式为准，其他版本可自行尝试。

## 🗄️ 数据库

- 默认 SQLite：`./db.sqlite`（`database.path`），GORM 自动迁移，`InitDB` 已加锁并做并发迁移重试（避免 Web/MCP 同时启动时建索引竞态）。
- 新工作流写入结构：`projects(name=小说名) → chapters(title=章节) → scenes(每个镜头一条：旁白、英文提示词、图片/音频路径、时长、seed、时间轴等)`；重复运行按「项目 + 章节」覆盖场景，不重复堆积。

## ⚙️ 配置说明（`config.yaml`）

| 段 | 关键项 | 说明 |
|---|---|---|
| `services.lmstudio` | `base_url`、`model`、`max_tokens`、`temperature` | 分镜提示词生成（OpenAI 兼容接口） |
| `services.mingimage` | `base_url`、`mode`、`draft_size`、`final_size`、`steps`、`flow_shift`、`cfg_scale`、`sampler`、`scheduler`、`prompt_suffix` | 生图服务；`cfg=1` 时负向词无效，约束写在正向 `prompt_suffix` |
| `services.indextts` | `project_dir`、`script_path`、`uv_bin`、`model_dir`、`lang`、`timeout_seconds` | IndexTTS 2.5 批处理；`project_dir` 默认 `~/index-tts`，`script_path` 默认仓库自带 `scripts/index_tts/batch_synth_v25.py` |
| `pipeline` | `output_dir`、`reference_audio`、`images_per_100_chars`、`min_shots`、`max_shots`、`silence_ms`、`seed_base`、`max_subtitle_chars_per_line`、`style_hint` | 流水线行为与分镜密度 |
| `database.path` | 默认 `./db.sqlite` | SQLite 路径 |

> 修改 `config.yaml` 后重启任务即可生效（每次运行都会重新加载配置），无需重启 Web 服务。
>
> 本机私有路径（如 index-tts 的实际位置、自定义模型目录）建议写到同目录的 **`config.local.yaml`**：它已被 `.gitignore` 忽略，会与 `config.yaml` 深度合并且优先级更高，路径支持 `~` 与环境变量展开。

## 🔌 MCP 工具

`main.go` 默认同时启动 MCP（stdio 模式）与 Web 服务，MCP 只暴露新工作流工具：

- `run_chapter_pipeline`（参数：`chapter_path`、`output_dir`、`title`、`style`、`shots`、`size`、`voice`、`from_stage`、`to_stage`、`force`、`skip_database`），执行完整 S1–S7 流水线。

## ❓ 常见问题

- **8080 端口被占用**：`lsof -nP -iTCP:8080 -sTCP:LISTEN` 找到旧进程并结束；或直接访问确认服务已在运行。
- **生图出现三格拼图 / 多格画面**：`cfg=1` 无负向词，不要在正向提示词里写 `no collage / no split screen / single frame` 等否定词，改为正向描述「单幅画面、单一场景」。
- **配音语速或音质异常**：上游 `indextts2 synth/batch` 固定加载 `indextts.infer_v2`（IndexTTS-2），与 2.5 权重不兼容；本项目已随仓库自带 `scripts/index_tts/batch_synth_v25.py`（驱动 `infer_v2_5`），流水线会自动调用，请勿改回上游 `tools/batch_synth_v25.py`。
- **依赖服务健康检查不过**：先运行 `./scripts/check-env.sh`，按输出里的 `→` 提示逐项处理；Web 仪表板上的提示与之一致。
- **TTS 很慢 / 卡顿**：IndexTTS 在 MPS 上加载约 14–20s、RTF≈4.9；S3 严格串行并通过 `$TMPDIR/nvw-indextts.lock` 排队，请勿手动并发调用。
- **剪映草稿只有字幕**：确认安装时已完成素材路径重写（见「剪映草稿说明」），并在关闭剪映后重新导入。
- **Web 页面还是旧样式**：确认启动的是最新构建（`go run main.go`），浏览器强刷；旧进程不会自动热更新。

## 📂 仓库结构

```
main.go                 入口：同时启动 MCP 与 Web
cmd/pipeline/           新工作流 CLI（S1–S7）
cmd/web_server/         Web 控制台与 /api/pipeline/* 接口
pkg/pipeline/           流水线核心（storyboard / manifest / lock / database / jianying）
pkg/tools/              lmstudio、mingimage、indextts2（CLI）、subtitle 客户端
pkg/capcut/             剪映草稿生成与安装（timeline_export.go）
pkg/database/           SQLite 模型与初始化
pkg/mcp/                MCP 工具注册（含 run_chapter_pipeline）
pkg/config/             配置加载与默认值（config.yaml + 可选 config.local.yaml）
scripts/                随仓库分发的辅助脚本：
  check-env.sh            一键环境自检（只读）
  sdserver/download-models.sh   下载 Ming-Image 生图模型（含 SHA256 校验）
  sdserver/start-sdserver.sh    启动 sd-server（默认 127.0.0.1:1235）
  index_tts/batch_synth_v25.py  IndexTTS 2.5 JSONL 批量合成脚本（驱动 infer_v2_5）
templates/              Web 控制台（index.html + css/main.css + js/*.js）
assets/                 参考音频、二维码、青绿主题背景 bg-qinglv.jpg、界面预览 screenshot-dashboard.jpg
input/                  小说章节输入
output/                 流水线输出（不入库）
docs/NEW_WORKFLOW_PLAN.md  新工作流设计与改动记录
```

> `./bin/sd-server`、`./models/`、`~/index-tts/` 都是本地依赖，已在 `.gitignore` 中忽略，不会进入仓库。

## 🛠️ 开发与测试

```bash
go build ./...                                   # 编译检查（国内可加 GOPROXY=https://goproxy.cn,direct）
go test ./pkg/pipeline ./pkg/database            # 新工作流单元测试（分镜切分、跨进程锁、并发建库等）
go test ./pkg/capcut -run TestRelocateDraftPaths # 剪映草稿素材路径重写测试
go run ./cmd/pipeline -chapter <章节> -from S1 -to S1   # 只跑准备阶段做冒烟测试
```

- 大视频素材（旧版网页背景 `assets/m1~m6.mp4`、示例视频 `幽灵客栈_chapter_07.mov`）已从仓库移除，`.gitignore` 已忽略 `*.mp4` / `*.mov` 等视频文件；如需演示视频请自行放到 `output/` 之外。
- `output/`、`db.sqlite`、构建产物与调试二进制均建议本地保留，不随仓库分发。
- `pkg/capcut/internal/{script,types}` 中有两个上游遗留测试的断言与当前草稿格式不一致，不影响新工作流，可忽略。

## 🗺️ 路线图

- [ ] P2（可选）：接入竖屏 mp4 合成（需自行安装 ffmpeg；当前可直接在剪映内导出视频）
- [ ] 分镜提示词多风格模板与角色一致性增强
- [ ] 批量多章节队列与任务历史持久化

## 📮 联系方式

- 邮箱：yuanhaozhuzhu@hotmail.com
- QQ 交流群：1053223644

<div align="center">
<img src="assets/qrcode_1772414579837.jpg" width="200" alt="芽豆小说剧" title="芽豆小说剧">
</div>

## 📄 许可证

本项目采用 MIT 许可证。
