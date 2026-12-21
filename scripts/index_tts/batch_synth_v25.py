#!/usr/bin/env python3
"""IndexTTS 2.5 JSONL 批量合成脚本（随 novel-video-workflow 仓库分发）。

背景：IndexTTS 上游 CLI（``indextts2 synth/batch``）固定加载
``indextts.infer_v2``（IndexTTS-2），与 IndexTTS-2.5 权重不兼容；本脚本直接驱动
``indextts.infer_v2_5.IndexTTS2``，一次加载模型合成整批任务。

本脚本不需要复制到 index-tts 项目里：由 novel-video-workflow 以
``uv run python <本脚本> --project-dir <index-tts 目录> ...`` 的方式调用，
uv 会使用 index-tts 项目的虚拟环境（因为工作目录是 index-tts 项目根目录）。

JSONL 行格式（每行一个任务）：
  {"text": "...", "voice": "ref.wav", "output": "out.wav",
   "lang": "zh",                      # 可选，默认 --lang
   "emotion_audio": "...", "emotion_text": "...", "emotion_vector": "0,0,...",
   "emotion_weight": "1.0",
   "duration_factor": 1.0, "max_text_tokens_per_segment": 120}

手动使用示例：
  cd ~/index-tts
  uv run python /path/to/novel-video-workflow/scripts/index_tts/batch_synth_v25.py \
      --project-dir ~/index-tts --batch-file tasks.jsonl \
      --model-dir checkpoints --lang zh
"""

from __future__ import annotations

import argparse
import json
import os
import sys
import time
from pathlib import Path


def _resolve(base: Path, value: str) -> str:
    p = Path(value).expanduser()
    if not p.is_absolute():
        p = base / p
    return str(p)


def load_tasks(batch_file: Path) -> list[dict]:
    base = batch_file.parent
    tasks = []
    for line_no, raw in enumerate(batch_file.read_text(encoding="utf-8").splitlines(), start=1):
        raw = raw.strip()
        if not raw:
            continue
        try:
            task = json.loads(raw)
        except json.JSONDecodeError as exc:
            raise SystemExit(f"ERROR: line {line_no} is not valid JSON: {exc}")
        if not task.get("text") or not task.get("voice") or not task.get("output"):
            raise SystemExit(f"ERROR: line {line_no} requires text, voice and output")
        task["voice"] = _resolve(base, task["voice"])
        task["output"] = _resolve(base, task["output"])
        if task.get("emotion_audio"):
            task["emotion_audio"] = _resolve(base, task["emotion_audio"])
        tasks.append(task)
    return tasks


def parse_vector(value: str) -> list[float]:
    parts = [p.strip() for p in str(value).split(",")]
    if len(parts) != 8:
        raise SystemExit(f"ERROR: emotion_vector must have 8 comma-separated numbers, got: {value!r}")
    return [float(p) for p in parts]


def resolve_project_root(arg: str | None) -> Path:
    """定位 index-tts 项目根目录（包含 indextts 包与 checkpoints 的目录）。"""
    if arg:
        return Path(arg).expanduser().resolve()
    cwd = Path.cwd().resolve()
    if (cwd / "indextts").is_dir():
        return cwd
    # 兼容被复制进 index-tts/tools/ 的旧用法
    script_parent = Path(__file__).resolve().parent.parent
    if (script_parent / "indextts").is_dir():
        return script_parent
    return cwd


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="IndexTTS 2.5 JSONL batch synthesis")
    parser.add_argument("--batch-file", required=True)
    parser.add_argument("--project-dir", default=None,
                        help="index-tts 项目根目录（默认：当前目录或脚本上级目录）")
    parser.add_argument("--model-dir", default="checkpoints")
    parser.add_argument("--lang", default="zh")
    parser.add_argument("--device", default=None)
    parser.add_argument("--verbose", action="store_true")
    parser.add_argument("--force", action="store_true")
    args = parser.parse_args(argv)

    batch_file = Path(args.batch_file).expanduser().resolve()
    tasks = load_tasks(batch_file)
    if not tasks:
        print("ERROR: no tasks in batch file", file=sys.stderr)
        return 2

    project_root = resolve_project_root(args.project_dir)
    if not (project_root / "indextts").is_dir():
        print(
            f"ERROR: {project_root} 下找不到 indextts 包。请确认已克隆 index-tts 项目，"
            "并用 --project-dir 指向它（或在 config.yaml 中设置 services.indextts.project_dir）。",
            file=sys.stderr,
        )
        return 2

    # Make sure the project root is cwd (infer_v2_5 sets HF_HUB_CACHE='./checkpoints/hf_cache')
    os.chdir(project_root)
    sys.path.insert(0, str(project_root))

    model_dir = Path(args.model_dir).expanduser()
    if not model_dir.is_absolute():
        model_dir = project_root / model_dir
    model_dir = model_dir.resolve()
    cfg_path = model_dir / "config.yaml"
    if not cfg_path.is_file():
        print(
            f"ERROR: config.yaml not found in {model_dir}\n"
            "       请先下载 IndexTTS-2.5 权重到 checkpoints/（见 README「依赖服务安装」）。",
            file=sys.stderr,
        )
        return 2

    pending = []
    for task in tasks:
        out = Path(task["output"])
        if out.exists() and out.stat().st_size > 0 and not args.force:
            print(f"SKIP (exists): {out}", flush=True)
            continue
        pending.append(task)
    if not pending:
        print("Batch complete: nothing to do", flush=True)
        return 0

    need_qwen = any(t.get("emotion_text") for t in pending)

    from indextts.infer_v2_5 import IndexTTS2

    t0 = time.time()
    tts = IndexTTS2(
        cfg_path=str(cfg_path),
        model_dir=str(model_dir),
        use_qwen_emo=need_qwen,
        device=args.device,
    )
    print(f"Model loaded in {time.time() - t0:.1f}s on device={tts.device} (qwen_emo={need_qwen})", flush=True)

    total = len(pending)
    for idx, task in enumerate(pending, start=1):
        out = Path(task["output"])
        out.parent.mkdir(parents=True, exist_ok=True)
        weight = float(task.get("emotion_weight", 1.0))
        kwargs: dict = {
            "spk_audio_prompt": task["voice"],
            "text": task["text"],
            "output_path": str(out),
            "lang": task.get("lang") or args.lang,
            "verbose": args.verbose,
        }
        if task.get("emotion_audio"):
            kwargs["emo_audio_prompt"] = task["emotion_audio"]
            kwargs["emo_alpha"] = weight
        if task.get("emotion_text"):
            kwargs["use_emo_text"] = True
            kwargs["emo_text"] = task["emotion_text"]
            kwargs["emo_alpha"] = weight
        if task.get("emotion_vector"):
            vec = parse_vector(task["emotion_vector"])
            normalize = getattr(tts, "normalize_emo_vec", None)
            if normalize is not None:
                vec = normalize(vec, apply_bias=True)
            kwargs["emo_vector"] = vec
            kwargs["emo_alpha"] = weight
        if task.get("duration_factor") is not None:
            kwargs["duration_factor"] = float(task["duration_factor"])
        if task.get("max_text_tokens_per_segment") is not None:
            kwargs["max_text_tokens_per_segment"] = int(task["max_text_tokens_per_segment"])

        t1 = time.time()
        print(f"[{idx}/{total}] synthesizing -> {out}", flush=True)
        tts.infer(**kwargs)
        if not out.is_file() or out.stat().st_size == 0:
            print(f"ERROR: output not created: {out}", file=sys.stderr)
            return 1
        print(f"[{idx}/{total}] done in {time.time() - t1:.1f}s: {out}", flush=True)

    print(f"Batch complete: {total} tasks generated", flush=True)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
