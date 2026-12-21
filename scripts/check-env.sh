#!/bin/sh
# 一键检查运行「小说视频工作流」所需的本地环境与依赖服务。
# 用法：
#   ./scripts/check-env.sh
#   INDEXTTS_DIR=/path/to/index-tts SD_MODEL_DIR=/path/to/models ./scripts/check-env.sh
# 未指定 INDEXTTS_DIR 时自动读取 config.local.yaml / config.yaml 的 services.indextts.project_dir。
#
# 说明：本脚本只做只读检查，不修改任何文件。Web 控制台启动后也会显示同样的健康状态。
set -u

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)

# 从配置文件（config.local.yaml 优先，其次 config.yaml）读取 services.indextts.project_dir
read_project_dir() {
    [ -f "$1" ] || return 0
    awk '
        /^services:[[:space:]]*$/ { in_services = 1; next }
        /^[^[:space:]#]/ { in_services = 0 }
        in_services && /^  indextts:[[:space:]]*$/ { in_indextts = 1; next }
        in_services && /^  [^[:space:]#]/ { in_indextts = 0 }
        in_indextts && /^    project_dir:/ {
            sub(/^    project_dir:[[:space:]]*/, "")
            print
            exit
        }
    ' "$1" | sed -e 's/[[:space:]]*$//' -e 's/^"//' -e 's/"$//' -e "s/^'//" -e "s/'$//"
}

if [ -z "${INDEXTTS_DIR:-}" ]; then
    INDEXTTS_DIR=$(read_project_dir "$ROOT/config.local.yaml")
    [ -z "$INDEXTTS_DIR" ] && INDEXTTS_DIR=$(read_project_dir "$ROOT/config.yaml")
    [ -z "$INDEXTTS_DIR" ] && INDEXTTS_DIR="~/index-tts"
fi
case "$INDEXTTS_DIR" in
    "~") INDEXTTS_DIR="$HOME" ;;
    "~/"*) INDEXTTS_DIR="$HOME/${INDEXTTS_DIR#\~/}" ;;
esac
SD_MODEL_DIR="${SD_MODEL_DIR:-$ROOT/models}"
LMSTUDIO_URL="${LMSTUDIO_URL:-http://127.0.0.1:1234}"
MINGIMAGE_URL="${MINGIMAGE_URL:-http://127.0.0.1:1235}"
REF_AUDIO="${REF_AUDIO:-$ROOT/assets/ref_audio/ref.m4a}"
BATCH_SCRIPT="$ROOT/scripts/index_tts/batch_synth_v25.py"

ok=0
fail=0

pass() { printf '  \033[32m✓\033[0m %s\n' "$1"; ok=$((ok + 1)); }
warn() { printf '  \033[33m!\033[0m %s\n      → %s\n' "$1" "$2"; fail=$((fail + 1)); }
info() { printf '\n\033[1m%s\033[0m\n' "$1"; }

info "1. 基础工具"
if command -v go >/dev/null 2>&1; then pass "Go: $(go version | awk '{print $3}')"; else warn "未找到 Go（需要 1.25+）" "https://go.dev/dl/"; fi
if command -v uv >/dev/null 2>&1; then pass "uv: $(uv --version 2>/dev/null | awk '{print $1, $2}')"; else warn "未找到 uv（IndexTTS 依赖管理需要）" "curl -LsSf https://astral.sh/uv/install.sh | sh"; fi

info "2. 提示词服务 LM Studio / OpenAI 兼容接口（${LMSTUDIO_URL}）"
if curl -fsS -m 3 "$LMSTUDIO_URL/v1/models" >/dev/null 2>&1; then
    pass "服务可访问"
else
    warn "无法访问 $LMSTUDIO_URL/v1/models" "启动 LM Studio 并加载模型后在 Developer 页开启本地服务，或配置 config.yaml 的 services.lmstudio.base_url"
fi

info "3. 生图服务（${MINGIMAGE_URL}）与模型"
if curl -fsS -m 3 "$MINGIMAGE_URL/sdcpp/v1/capabilities" >/dev/null 2>&1; then
    pass "sd-server 可访问（async 模式）"
else
    warn "无法访问 $MINGIMAGE_URL/sdcpp/v1/capabilities" "运行 ./scripts/sdserver/start-sdserver.sh；若用 A1111/Forge，请把 services.mingimage.mode 设为 sync 并改 base_url"
fi
for f in \
    "$SD_MODEL_DIR/checkpoints/Ming-Image-0.2-Design-Q4_K_M.gguf" \
    "$SD_MODEL_DIR/checkpoints/Ming-Image-0.2-Ling-Mini-2.0-Q4_K_M.gguf" \
    "$SD_MODEL_DIR/checkpoints/ming_image_vae_bf16.safetensors" \
    "$SD_MODEL_DIR/tokenizer/tokenizer.json"; do
    if [ -f "$f" ]; then pass "模型存在: $(basename "$f")"; else warn "缺少模型文件: $f" "运行 ./scripts/sdserver/download-models.sh"; fi
done

info "4. 配音 IndexTTS 2.5（${INDEXTTS_DIR}）"
if [ -d "$INDEXTTS_DIR/indextts" ]; then
    pass "index-tts 项目目录存在"
    if [ -f "$INDEXTTS_DIR/indextts/infer_v2_5.py" ]; then pass "包含 IndexTTS 2.5 推理代码（indextts/infer_v2_5.py）"; else warn "未找到 indextts/infer_v2_5.py" "请使用支持 IndexTTS-2.5 的 index-tts 版本"; fi
    if [ -f "$INDEXTTS_DIR/checkpoints/config.yaml" ]; then pass "已下载 IndexTTS-2.5 权重（checkpoints/config.yaml）"; else warn "缺少 checkpoints/config.yaml" "按 README「依赖服务安装 · IndexTTS 2.5」下载模型权重到 checkpoints/"; fi
else
    warn "未找到 index-tts 项目目录: $INDEXTTS_DIR" "git clone https://github.com/index-tts/index-tts.git ~/index-tts，并在 config.local.yaml 设置 services.indextts.project_dir"
fi
if [ -f "$BATCH_SCRIPT" ]; then pass "批量脚本存在: scripts/index_tts/batch_synth_v25.py"; else warn "缺少批量脚本 $BATCH_SCRIPT" "请确认仓库完整（git clone 本仓库）"; fi

info "5. 参考音频"
if [ -f "$REF_AUDIO" ]; then pass "参考音频存在: $REF_AUDIO"; else warn "缺少参考音频: $REF_AUDIO" "放入一段清晰人声音频（wav/m4a），或修改 config.yaml 的 pipeline.reference_audio"; fi

printf '\n检查完成：%d 项通过，%d 项需要处理。\n' "$ok" "$fail"
if [ "$fail" -gt 0 ]; then
    printf '详细安装步骤见 README.md 的「依赖服务安装」。\n'
    exit 1
fi
printf '环境就绪，可以运行：go run main.go 或 go run ./cmd/pipeline -chapter input/...\n'
