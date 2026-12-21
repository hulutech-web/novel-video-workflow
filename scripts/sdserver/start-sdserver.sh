#!/bin/sh
# 启动 stable-diffusion.cpp 的 sd-server，为「小说视频工作流」提供 Ming-Image 生图服务。
#
# 前置条件：
#   1. 已准备 sd-server 可执行文件（以下任意一种）：
#        - 放到 ./bin/sd-server
#        - 已加入 PATH（command -v sd-server）
#        - 通过 SD_SERVER_BIN=/path/to/sd-server 指定
#      可从 https://github.com/leejet/stable-diffusion.cpp/releases 下载 macOS arm64 版本
#      （下载后如被 Gatekeeper 拦截，执行：xattr -dr com.apple.quarantine <目录>）
#   2. 已下载模型：./scripts/sdserver/download-models.sh
#
# 用法：
#   ./scripts/sdserver/start-sdserver.sh            # 默认 127.0.0.1:1235（前台运行，Ctrl+C 停止）
#   PORT=1235 ./scripts/sdserver/start-sdserver.sh
#   SD_MODEL_DIR=/data/models ./scripts/sdserver/start-sdserver.sh
#
# 启动后把 config.yaml 中 services.mingimage 设为：
#   base_url: "http://127.0.0.1:1235"
#   mode: "async"
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
MODEL_DIR="${SD_MODEL_DIR:-$ROOT/models}"
HOST="${HOST:-127.0.0.1}"
PORT="${PORT:-1235}"

SD_SERVER_BIN="${SD_SERVER_BIN:-}"
if [ -z "$SD_SERVER_BIN" ]; then
    if [ -x "$ROOT/bin/sd-server" ]; then
        SD_SERVER_BIN="$ROOT/bin/sd-server"
    elif command -v sd-server >/dev/null 2>&1; then
        SD_SERVER_BIN=$(command -v sd-server)
    elif [ -x "$ROOT/sd-server" ]; then
        SD_SERVER_BIN="$ROOT/sd-server"
    else
        printf '找不到 sd-server 可执行文件。\n' >&2
        printf '请从 https://github.com/leejet/stable-diffusion.cpp/releases 下载后放到 ./bin/sd-server，\n' >&2
        printf '或用环境变量指定：SD_SERVER_BIN=/path/to/sd-server ./scripts/sdserver/start-sdserver.sh\n' >&2
        exit 1
    fi
fi

DIT_MODEL="$MODEL_DIR/checkpoints/Ming-Image-0.2-Design-Q4_K_M.gguf"
TEXT_ENCODER="$MODEL_DIR/checkpoints/Ming-Image-0.2-Ling-Mini-2.0-Q4_K_M.gguf"
VAE_MODEL="$MODEL_DIR/checkpoints/ming_image_vae_bf16.safetensors"
TOKENIZER="$MODEL_DIR/tokenizer/tokenizer.json"

missing=0
for f in "$DIT_MODEL" "$TEXT_ENCODER" "$VAE_MODEL" "$TOKENIZER"; do
    if [ ! -f "$f" ]; then
        printf '缺少模型文件: %s\n' "$f" >&2
        missing=1
    fi
done
if [ "$missing" -ne 0 ]; then
    printf '请先运行: ./scripts/sdserver/download-models.sh\n' >&2
    exit 1
fi

THREADS="${SD_THREADS:-$(sysctl -n hw.perflevel0.physicalcpu 2>/dev/null || echo 8)}"
VAE_BACKEND="${VAE_BACKEND:-cpu}"

printf '启动 sd-server: http://%s:%s（模型目录 %s，线程 %s）\n' "$HOST" "$PORT" "$MODEL_DIR" "$THREADS"
printf '就绪判断: curl http://%s:%s/sdcpp/v1/capabilities\n' "$HOST" "$PORT"
exec "$SD_SERVER_BIN" \
    --listen-ip "$HOST" \
    --listen-port "$PORT" \
    --model-dir "$MODEL_DIR" \
    --diffusion-model "$DIT_MODEL" \
    --llm "$TEXT_ENCODER" \
    --vae "$VAE_MODEL" \
    --tokenizer "$TOKENIZER" \
    --backend "vae=$VAE_BACKEND" \
    --threads "$THREADS"
