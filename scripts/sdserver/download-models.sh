#!/bin/sh
# 下载 Ming-Image 0.2 Design（stable-diffusion.cpp 版）生图所需的 4 个模型文件到 ./models：
#   models/checkpoints/Ming-Image-0.2-Design-Q4_K_M.gguf        DiT 扩散模型 (约 4.1 GB)
#   models/checkpoints/Ming-Image-0.2-Ling-Mini-2.0-Q4_K_M.gguf 文本编码器 (约 11.8 GB)
#   models/checkpoints/ming_image_vae_bf16.safetensors          VAE (约 254 MB)
#   models/tokenizer/tokenizer.json                             Ling tokenizer (约 12 MB)
#
# 用法：
#   ./scripts/sdserver/download-models.sh
#   HF_ENDPOINT=https://huggingface.co ./scripts/sdserver/download-models.sh   # 走官方源
#   SD_MODEL_DIR=/path/to/models ./scripts/sdserver/download-models.sh         # 自定义目录
# 默认走 hf-mirror.com 镜像（国内网络更稳）。支持断点续传与 SHA256 校验。
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
MODEL_DIR="${SD_MODEL_DIR:-$ROOT/models}"
HF="${HF_ENDPOINT:-https://hf-mirror.com}"

DIT_MODEL="$MODEL_DIR/checkpoints/Ming-Image-0.2-Design-Q4_K_M.gguf"
TEXT_ENCODER="$MODEL_DIR/checkpoints/Ming-Image-0.2-Ling-Mini-2.0-Q4_K_M.gguf"
VAE_MODEL="$MODEL_DIR/checkpoints/ming_image_vae_bf16.safetensors"
TOKENIZER="$MODEL_DIR/tokenizer/tokenizer.json"

file_size() {
    if stat -f%z "$1" >/dev/null 2>&1; then stat -f%z "$1"; else stat -c%s "$1"; fi
}

# fetch <url> <dest> <size> <sha256>
fetch() {
    url="$1"; dest="$2"; expect_size="$3"; expect_sha="$4"
    name=$(basename -- "$dest")

    if [ -f "$dest" ] && [ "$(file_size "$dest")" = "$expect_size" ]; then
        printf '已存在，跳过下载: %s\n' "$name"
    else
        printf '下载: %s\n  <- %s\n' "$name" "$url"
        curl -fL --retry 5 --retry-delay 3 -C - -o "$dest" "$url"
    fi

    actual_size=$(file_size "$dest")
    if [ "$actual_size" != "$expect_size" ]; then
        printf '大小不符: %s（期望 %s，实际 %s）\n' "$dest" "$expect_size" "$actual_size" >&2
        return 1
    fi
    actual_sha=$(shasum -a 256 "$dest" | awk '{print $1}')
    if [ "$actual_sha" != "$expect_sha" ]; then
        printf 'SHA256 校验失败: %s\n  期望 %s\n  实际 %s\n' "$dest" "$expect_sha" "$actual_sha" >&2
        return 1
    fi
    printf '校验通过: %s\n' "$name"
}

mkdir -p "$MODEL_DIR/checkpoints" "$MODEL_DIR/tokenizer"

# 1) DiT 扩散模型（Xylolabs 为 stable-diffusion.cpp 验证过的 GGUF 量化）
fetch "$HF/Xylolabs/Ming-Image-0.2-Design-GGUF/resolve/main/Ming-Image-0.2-Design-Q4_K_M.gguf" \
    "$DIT_MODEL" 4130650240 4364d9af52a8bf631af3b01ae78c5f117e16127ae72d7ff5cd919b00db07b39c

# 2) 文本编码器（Ling Mini 2.0 主干；文件名沿用 Ming Studio 的约定）
if [ -f "$TEXT_ENCODER" ] && [ "$(file_size "$TEXT_ENCODER")" -gt 10000000000 ]; then
    printf '已存在，跳过: %s\n' "$(basename -- "$TEXT_ENCODER")"
else
    fetch "$HF/Xylolabs/Ming-Image-0.2-Design-GGUF/resolve/main/Ming-Image-0.2-Design-TE-Q4_K_M.gguf" \
        "$TEXT_ENCODER" 11824608256 809d42f059c2791c6440cdb11af9396326a1cc1c1d221201c5d610bf6ca15a95
fi

# 3) VAE（Comfy-Org 单文件发布，0.1 / 0.2 通用）
fetch "$HF/Comfy-Org/Ming-Image/resolve/main/vae/ming_image_vae_bf16.safetensors" \
    "$VAE_MODEL" 253816696 7f5bed402dc8c77dc2e0ab1929a85d4df433b7cf7b599dfa8c353da98db0b90a

# 4) Ling tokenizer.json
fetch "$HF/Xylolabs/Ming-Image-0.2-Design-GGUF/resolve/main/tokenizer.json" \
    "$TOKENIZER" 12210709 e7ff01708d504f7bf4dbf7f5815adde57bab9a40e7f563ab6ad1acace4464917

printf '\n模型目录: %s\n' "$MODEL_DIR"
ls -lh "$MODEL_DIR/checkpoints" "$MODEL_DIR/tokenizer"
printf '\n下一步：./scripts/sdserver/start-sdserver.sh\n'
