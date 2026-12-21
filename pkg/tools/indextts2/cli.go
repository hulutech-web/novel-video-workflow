package indextts2

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"go.uber.org/zap"

	"novel-video-workflow/pkg/config"
)

// BatchTask 对应 `indextts2 batch` 的 JSONL 行格式（字段名与 indextts/cli_v2.py 一致）
type BatchTask struct {
	Text          string `json:"text"`
	Voice         string `json:"voice,omitempty"`
	Output        string `json:"output"`
	EmotionAudio  string `json:"emotion_audio,omitempty"`
	EmotionText   string `json:"emotion_text,omitempty"`
	EmotionVector string `json:"emotion_vector,omitempty"`
	EmotionWeight string `json:"emotion_weight,omitempty"`
}

// CLIRunner 通过 `uv run indextts2 batch` 驱动本地 IndexTTS 2.5 项目
// （一次加载模型合成整章，避免依赖 Gradio WebUI 的协议细节）。
type CLIRunner struct {
	ProjectDir string
	ScriptPath string
	UvBin      string
	ModelDir   string
	Lang       string
	Timeout    time.Duration
	Logger     *zap.Logger
}

// NewCLIRunner 创建 CLI 运行器
func NewCLIRunner(cfg config.IndexTTSConfig, logger *zap.Logger) *CLIRunner {
	if logger == nil {
		logger = zap.NewNop()
	}
	return &CLIRunner{
		ProjectDir: cfg.ProjectDir,
		ScriptPath: cfg.ScriptPath,
		UvBin:      cfg.UvBin,
		ModelDir:   cfg.ModelDir,
		Lang:       cfg.Lang,
		Timeout:    cfg.Timeout(),
		Logger:     logger,
	}
}

// resolveUv 查找 uv 可执行文件
func (r *CLIRunner) resolveUv() (string, error) {
	candidates := []string{r.UvBin}
	if r.UvBin == "" || r.UvBin == "uv" {
		candidates = []string{"uv"}
		if home, err := os.UserHomeDir(); err == nil {
			candidates = append(candidates, filepath.Join(home, ".local", "bin", "uv"))
		}
		candidates = append(candidates, "/opt/homebrew/bin/uv", "/usr/local/bin/uv")
	}
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if p, err := exec.LookPath(c); err == nil {
			return p, nil
		}
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c, nil
		}
	}
	return "", fmt.Errorf("找不到 uv 可执行文件（配置 indextts.uv_bin=%q）", r.UvBin)
}

// DefaultBatchScript 随本仓库分发的 IndexTTS 2.5 批量合成脚本（相对项目根目录）。
// 上游 `indextts2 synth/batch` CLI 固定加载 indextts.infer_v2（IndexTTS-2），
// 与 2.5 权重不兼容，所以用仓库自带的 scripts/index_tts/batch_synth_v25.py
// 直接驱动 infer_v2_5；无需把脚本复制进 index-tts 项目。
const DefaultBatchScript = "scripts/index_tts/batch_synth_v25.py"

// resolveScript 定位批量脚本：配置项 script_path 为绝对路径时直接使用；
// 相对路径依次在当前目录、可执行文件目录及其上级目录中查找。
func (r *CLIRunner) resolveScript() (string, error) {
	rel := r.ScriptPath
	if rel == "" {
		rel = DefaultBatchScript
	}
	if filepath.IsAbs(rel) {
		if info, err := os.Stat(rel); err == nil && !info.IsDir() {
			return rel, nil
		}
		return "", fmt.Errorf("IndexTTS 2.5 批量脚本不存在: %s（检查 services.indextts.script_path）", rel)
	}

	var bases []string
	if wd, err := os.Getwd(); err == nil {
		bases = append(bases, wd)
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		bases = append(bases, dir, filepath.Dir(dir))
	}
	for _, base := range bases {
		candidate := filepath.Join(base, rel)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("找不到 IndexTTS 2.5 批量脚本 %q（已查找: %v）；请在项目根目录运行，或把 services.indextts.script_path 设为绝对路径", rel, bases)
}

// Health 检查 IndexTTS 项目、模型权重、批量脚本与 uv 是否就绪
func (r *CLIRunner) Health(ctx context.Context) error {
	if r.ProjectDir == "" {
		return fmt.Errorf("未配置 services.indextts.project_dir")
	}
	abs, err := filepath.Abs(r.ProjectDir)
	if err != nil {
		return err
	}
	if info, err := os.Stat(abs); err != nil || !info.IsDir() {
		return fmt.Errorf("IndexTTS 项目目录不存在: %s（请克隆 index-tts 并设置 services.indextts.project_dir）", abs)
	}
	if info, err := os.Stat(filepath.Join(abs, "indextts")); err != nil || !info.IsDir() {
		return fmt.Errorf("%s 不是有效的 index-tts 项目目录（缺少 indextts/ 包）", abs)
	}
	cfgPath := filepath.Join(r.resolveModelDir(), "config.yaml")
	if _, err := os.Stat(cfgPath); err != nil {
		return fmt.Errorf("未找到 IndexTTS 模型配置: %s（请先下载 IndexTTS-2.5 权重到 checkpoints/，见 README）", cfgPath)
	}
	if _, err := r.resolveScript(); err != nil {
		return err
	}
	if _, err := r.resolveUv(); err != nil {
		return err
	}
	return nil
}

// resolveModelDir 返回绝对模型目录
func (r *CLIRunner) resolveModelDir() string {
	if filepath.IsAbs(r.ModelDir) {
		return r.ModelDir
	}
	base := r.ProjectDir
	if abs, err := filepath.Abs(base); err == nil {
		base = abs
	}
	return filepath.Join(base, r.ModelDir)
}

// WriteBatchFile 把任务写成 JSONL
func WriteBatchFile(batchFile string, tasks []BatchTask) error {
	if err := os.MkdirAll(filepath.Dir(batchFile), 0o755); err != nil {
		return err
	}
	var buf bytes.Buffer
	for _, t := range tasks {
		line, err := json.Marshal(t)
		if err != nil {
			return err
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	return os.WriteFile(batchFile, buf.Bytes(), 0o644)
}

// BatchSynthesize 写出 batch JSONL 并调用仓库自带的 scripts/index_tts/batch_synth_v25.py（IndexTTS 2.5 / infer_v2_5）
// 每条任务的 Output 应为绝对路径。
func (r *CLIRunner) BatchSynthesize(ctx context.Context, batchFile string, tasks []BatchTask) error {
	if len(tasks) == 0 {
		return nil
	}
	if err := WriteBatchFile(batchFile, tasks); err != nil {
		return fmt.Errorf("写入 batch 文件失败: %w", err)
	}
	uv, err := r.resolveUv()
	if err != nil {
		return err
	}
	absProject, err := filepath.Abs(r.ProjectDir)
	if err != nil {
		return err
	}
	absBatch, err := filepath.Abs(batchFile)
	if err != nil {
		return err
	}
	scriptPath, err := r.resolveScript()
	if err != nil {
		return err
	}

	lang := r.Lang
	if lang == "" {
		lang = "zh"
	}
	args := []string{
		"run", "python", scriptPath,
		"--project-dir", absProject,
		"--batch-file", absBatch,
		"--model-dir", r.resolveModelDir(),
		"--lang", lang,
		"--force",
	}

	timeout := r.Timeout
	if timeout <= 0 {
		timeout = time.Hour
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, uv, args...)
	cmd.Dir = absProject
	cmd.Env = append(os.Environ(), "PYTHONUNBUFFERED=1")

	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out

	r.Logger.Info("启动 IndexTTS 2.5 batch",
		zap.String("dir", absProject),
		zap.String("script", scriptPath),
		zap.String("batch_file", absBatch),
		zap.Int("tasks", len(tasks)))

	start := time.Now()
	err = cmd.Run()
	elapsed := time.Since(start)

	if err != nil {
		tail := tailLines(out.String(), 25)
		r.Logger.Error("IndexTTS 2.5 batch 失败",
			zap.Duration("elapsed", elapsed),
			zap.Error(err),
			zap.String("output_tail", tail))
		if runCtx.Err() == context.DeadlineExceeded {
			return fmt.Errorf("IndexTTS 2.5 batch 超时（%s）: %s", timeout, tail)
		}
		return fmt.Errorf("IndexTTS 2.5 batch 失败: %w\n%s", err, tail)
	}

	r.Logger.Info("IndexTTS 2.5 batch 完成", zap.Duration("elapsed", elapsed))
	return nil
}

func tailLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
