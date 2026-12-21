// Package config 统一加载 config.yaml，并为新工作流（Ming-Image + IndexTTS 2.5 + LM Studio）
// 提供带默认值的强类型配置。旧的 legacy 配置仍通过 viper 全局实例可读。
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/viper"
)

// LMStudioConfig LM Studio（OpenAI 兼容）配置
type LMStudioConfig struct {
	BaseURL        string  `mapstructure:"base_url"`
	Model          string  `mapstructure:"model"`
	APIKey         string  `mapstructure:"api_key"`
	TimeoutSeconds int     `mapstructure:"timeout_seconds"`
	Temperature    float64 `mapstructure:"temperature"`
	MaxTokens      int     `mapstructure:"max_tokens"`
}

// MingImageConfig Ming-Image sd-server 配置
type MingImageConfig struct {
	BaseURL        string  `mapstructure:"base_url"`
	Mode           string  `mapstructure:"mode"`
	DraftSize      string  `mapstructure:"draft_size"`
	FinalSize      string  `mapstructure:"final_size"`
	Steps          int     `mapstructure:"steps"`
	FlowShift      float64 `mapstructure:"flow_shift"`
	CFGScale       float64 `mapstructure:"cfg_scale"`
	Sampler        string  `mapstructure:"sampler"`
	Scheduler      string  `mapstructure:"scheduler"`
	TimeoutSeconds int     `mapstructure:"timeout_seconds"`
	PollIntervalMs int     `mapstructure:"poll_interval_ms"`
	PromptSuffix   string  `mapstructure:"prompt_suffix"`
}

// IndexTTSConfig IndexTTS 2.5 CLI 配置
type IndexTTSConfig struct {
	ProjectDir     string `mapstructure:"project_dir"`
	ScriptPath     string `mapstructure:"script_path"`
	UvBin          string `mapstructure:"uv_bin"`
	ModelDir       string `mapstructure:"model_dir"`
	Lang           string `mapstructure:"lang"`
	TimeoutSeconds int    `mapstructure:"timeout_seconds"`
}

// PipelineConfig 新工作流参数
type PipelineConfig struct {
	OutputDir               string  `mapstructure:"output_dir"`
	ReferenceAudio          string  `mapstructure:"reference_audio"`
	ImagesPer100Chars       float64 `mapstructure:"images_per_100_chars"`
	MinShots                int     `mapstructure:"min_shots"`
	MaxShots                int     `mapstructure:"max_shots"`
	MaxCharsPerChunk        int     `mapstructure:"max_chars_per_chunk"`
	SilenceMs               int     `mapstructure:"silence_ms"`
	SeedBase                int     `mapstructure:"seed_base"`
	MaxSubtitleCharsPerLine int     `mapstructure:"max_subtitle_chars_per_line"`
	StyleHint               string  `mapstructure:"style_hint"`
}

// Services 外部服务配置
type Services struct {
	LMStudio  LMStudioConfig  `mapstructure:"lmstudio"`
	MingImage MingImageConfig `mapstructure:"mingimage"`
	IndexTTS  IndexTTSConfig  `mapstructure:"indextts"`
}

// Config 顶层配置
type Config struct {
	Services Services       `mapstructure:"services"`
	Pipeline PipelineConfig `mapstructure:"pipeline"`
}

// LMStudioTimeout LM Studio 请求超时
func (c *LMStudioConfig) Timeout() time.Duration {
	if c.TimeoutSeconds <= 0 {
		return 300 * time.Second
	}
	return time.Duration(c.TimeoutSeconds) * time.Second
}

// Timeout Ming-Image 单张图生成超时
func (c *MingImageConfig) Timeout() time.Duration {
	if c.TimeoutSeconds <= 0 {
		return 900 * time.Second
	}
	return time.Duration(c.TimeoutSeconds) * time.Second
}

// PollInterval 异步任务轮询间隔
func (c *MingImageConfig) PollInterval() time.Duration {
	if c.PollIntervalMs <= 0 {
		return 1500 * time.Millisecond
	}
	return time.Duration(c.PollIntervalMs) * time.Millisecond
}

// Timeout IndexTTS batch 超时
func (c *IndexTTSConfig) Timeout() time.Duration {
	if c.TimeoutSeconds <= 0 {
		return 3600 * time.Second
	}
	return time.Duration(c.TimeoutSeconds) * time.Second
}

// defaults 返回一份带默认值的配置
func defaults() *Config {
	return &Config{
		Services: Services{
			LMStudio: LMStudioConfig{
				BaseURL:        "http://127.0.0.1:1234",
				Model:          "z-image-engineer-v6",
				APIKey:         "lm-studio",
				TimeoutSeconds: 300,
				Temperature:    0.7,
				MaxTokens:      512,
			},
			MingImage: MingImageConfig{
				BaseURL:        "http://127.0.0.1:1235",
				Mode:           "async",
				DraftSize:      "512x896",
				FinalSize:      "768x1344",
				Steps:          11,
				FlowShift:      6,
				CFGScale:       1.0,
				Sampler:        "euler",
				Scheduler:      "discrete",
				TimeoutSeconds: 900,
				PollIntervalMs: 1500,
				PromptSuffix:   "竖构图，9:16，电影感画面，画面中不要出现任何文字、字幕、水印、logo",
			},
			IndexTTS: IndexTTSConfig{
				ProjectDir:     "~/index-tts",
				ScriptPath:     "scripts/index_tts/batch_synth_v25.py",
				UvBin:          "uv",
				ModelDir:       "checkpoints",
				Lang:           "zh",
				TimeoutSeconds: 3600,
			},
		},
		Pipeline: PipelineConfig{
			OutputDir:               "output",
			ReferenceAudio:          "./assets/ref_audio/ref.m4a",
			ImagesPer100Chars:       1.8,
			MinShots:                6,
			MaxShots:                24,
			MaxCharsPerChunk:        2200,
			SilenceMs:               250,
			SeedBase:                42,
			MaxSubtitleCharsPerLine: 16,
			StyleHint:               "悬疑、写实电影感，统一色调，人物形象前后一致",
		},
	}
}

// Default 返回内置默认配置（用于找不到 config.yaml 时的兜底）
func Default() *Config {
	return defaults()
}

// FindConfigFile 按优先级查找 config.yaml：显式路径 > 当前目录 > 可执行文件目录 > 上级目录
func FindConfigFile(explicit string) (string, error) {
	if explicit != "" {
		if _, err := os.Stat(explicit); err != nil {
			return "", fmt.Errorf("配置文件不存在: %s", explicit)
		}
		return explicit, nil
	}
	var candidates []string
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(wd, "config.yaml"))
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates, filepath.Join(dir, "config.yaml"))
		candidates = append(candidates, filepath.Join(filepath.Dir(dir), "config.yaml"))
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, nil
		}
	}
	return "", fmt.Errorf("未找到 config.yaml（查找过: %v）", candidates)
}

// Load 读取 config.yaml 并填充默认值。同时把配置写入全局 viper，供 legacy 代码
// （如 database.InitDatabaseFromConfig）继续使用。
func Load(explicitPath string) (*Config, error) {
	path, err := FindConfigFile(explicitPath)
	if err != nil {
		return nil, err
	}

	v := viper.New()
	v.SetConfigFile(path)
	if err := v.ReadInConfig(); err != nil {
		return nil, fmt.Errorf("读取配置文件失败 %s: %w", path, err)
	}
	merged := v.AllSettings()

	// 可选本地覆盖：同目录 config.local.yaml（不入库），用于填写本机依赖路径等私有配置。
	// 优先级：config.local.yaml > config.yaml > 内置默认值。
	var localSettings map[string]interface{}
	localPath := filepath.Join(filepath.Dir(path), "config.local.yaml")
	if info, err := os.Stat(localPath); err == nil && !info.IsDir() {
		lv := viper.New()
		lv.SetConfigFile(localPath)
		if err := lv.ReadInConfig(); err != nil {
			return nil, fmt.Errorf("读取本地覆盖配置失败 %s: %w", localPath, err)
		}
		localSettings = lv.AllSettings()
		merged = mergeMaps(merged, localSettings)
	}

	mv := viper.New()
	if err := mv.MergeConfigMap(merged); err != nil {
		return nil, fmt.Errorf("合并配置失败: %w", err)
	}
	cfg := defaults()
	if err := mv.Unmarshal(cfg); err != nil {
		return nil, fmt.Errorf("解析配置失败 %s: %w", path, err)
	}
	applyDefaults(cfg)

	// 同步到全局 viper（legacy 代码通过 viper.GetString 读取 database.path 等）
	viper.SetConfigFile(path)
	if err := viper.ReadInConfig(); err != nil {
		return nil, fmt.Errorf("读取全局配置失败 %s: %w", path, err)
	}
	if len(localSettings) > 0 {
		for k, val := range flattenMap(localSettings, "") {
			viper.Set(k, val)
		}
	}

	return cfg, nil
}

// mergeMaps 深度合并两个配置 map，override 中的键优先。
func mergeMaps(base, override map[string]interface{}) map[string]interface{} {
	out := make(map[string]interface{}, len(base)+len(override))
	for k, v := range base {
		out[k] = v
	}
	for k, ov := range override {
		if bv, ok := out[k]; ok {
			bm, bok := bv.(map[string]interface{})
			om, ook := ov.(map[string]interface{})
			if bok && ook {
				out[k] = mergeMaps(bm, om)
				continue
			}
		}
		out[k] = ov
	}
	return out
}

// flattenMap 把嵌套 map 展开为 viper 可用的点分键。
func flattenMap(in map[string]interface{}, prefix string) map[string]interface{} {
	out := map[string]interface{}{}
	for k, v := range in {
		key := k
		if prefix != "" {
			key = prefix + "." + k
		}
		if m, ok := v.(map[string]interface{}); ok {
			for ck, cv := range flattenMap(m, key) {
				out[ck] = cv
			}
			continue
		}
		out[key] = v
	}
	return out
}

// expandPath 展开路径中的 ~ 与环境变量；相对路径保持不变（由调用方按需转绝对路径）。
func expandPath(p string) string {
	if p == "" {
		return p
	}
	p = os.ExpandEnv(p)
	if p == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
	}
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

func applyDefaults(cfg *Config) {
	d := defaults()
	if cfg.Services.LMStudio.BaseURL == "" {
		cfg.Services.LMStudio.BaseURL = d.Services.LMStudio.BaseURL
	}
	if cfg.Services.LMStudio.Model == "" {
		cfg.Services.LMStudio.Model = d.Services.LMStudio.Model
	}
	if cfg.Services.LMStudio.TimeoutSeconds <= 0 {
		cfg.Services.LMStudio.TimeoutSeconds = d.Services.LMStudio.TimeoutSeconds
	}
	if cfg.Services.LMStudio.MaxTokens <= 0 {
		cfg.Services.LMStudio.MaxTokens = d.Services.LMStudio.MaxTokens
	}
	if cfg.Services.MingImage.BaseURL == "" {
		cfg.Services.MingImage.BaseURL = d.Services.MingImage.BaseURL
	}
	if cfg.Services.MingImage.Mode == "" {
		cfg.Services.MingImage.Mode = d.Services.MingImage.Mode
	}
	if cfg.Services.MingImage.DraftSize == "" {
		cfg.Services.MingImage.DraftSize = d.Services.MingImage.DraftSize
	}
	if cfg.Services.MingImage.FinalSize == "" {
		cfg.Services.MingImage.FinalSize = d.Services.MingImage.FinalSize
	}
	if cfg.Services.MingImage.Steps <= 0 {
		cfg.Services.MingImage.Steps = d.Services.MingImage.Steps
	}
	if cfg.Services.MingImage.Sampler == "" {
		cfg.Services.MingImage.Sampler = d.Services.MingImage.Sampler
	}
	if cfg.Services.MingImage.Scheduler == "" {
		cfg.Services.MingImage.Scheduler = d.Services.MingImage.Scheduler
	}
	if cfg.Services.MingImage.TimeoutSeconds <= 0 {
		cfg.Services.MingImage.TimeoutSeconds = d.Services.MingImage.TimeoutSeconds
	}
	if cfg.Services.MingImage.PollIntervalMs <= 0 {
		cfg.Services.MingImage.PollIntervalMs = d.Services.MingImage.PollIntervalMs
	}
	if cfg.Services.IndexTTS.ProjectDir == "" {
		cfg.Services.IndexTTS.ProjectDir = d.Services.IndexTTS.ProjectDir
	}
	cfg.Services.IndexTTS.ProjectDir = expandPath(cfg.Services.IndexTTS.ProjectDir)
	if cfg.Services.IndexTTS.ScriptPath == "" {
		cfg.Services.IndexTTS.ScriptPath = d.Services.IndexTTS.ScriptPath
	}
	cfg.Services.IndexTTS.ScriptPath = expandPath(cfg.Services.IndexTTS.ScriptPath)
	if cfg.Services.IndexTTS.UvBin == "" {
		cfg.Services.IndexTTS.UvBin = d.Services.IndexTTS.UvBin
	}
	if cfg.Services.IndexTTS.ModelDir == "" {
		cfg.Services.IndexTTS.ModelDir = d.Services.IndexTTS.ModelDir
	}
	if cfg.Services.IndexTTS.TimeoutSeconds <= 0 {
		cfg.Services.IndexTTS.TimeoutSeconds = d.Services.IndexTTS.TimeoutSeconds
	}
	if cfg.Pipeline.OutputDir == "" {
		cfg.Pipeline.OutputDir = d.Pipeline.OutputDir
	}
	if cfg.Pipeline.ImagesPer100Chars <= 0 {
		cfg.Pipeline.ImagesPer100Chars = d.Pipeline.ImagesPer100Chars
	}
	if cfg.Pipeline.MinShots <= 0 {
		cfg.Pipeline.MinShots = d.Pipeline.MinShots
	}
	if cfg.Pipeline.MaxShots <= 0 {
		cfg.Pipeline.MaxShots = d.Pipeline.MaxShots
	}
	if cfg.Pipeline.MaxCharsPerChunk <= 0 {
		cfg.Pipeline.MaxCharsPerChunk = d.Pipeline.MaxCharsPerChunk
	}
	if cfg.Pipeline.MaxSubtitleCharsPerLine <= 0 {
		cfg.Pipeline.MaxSubtitleCharsPerLine = d.Pipeline.MaxSubtitleCharsPerLine
	}
	if cfg.Pipeline.ReferenceAudio == "" {
		cfg.Pipeline.ReferenceAudio = d.Pipeline.ReferenceAudio
	}
	cfg.Pipeline.ReferenceAudio = expandPath(cfg.Pipeline.ReferenceAudio)
}
