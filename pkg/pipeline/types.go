// Package pipeline 实现新工作流：以镜头（Shot）为核心的可恢复流水线。
//
//	S1 准备    读取章节文本，生成 content.txt / chapter.json
//	S2 分镜    调用 LM Studio（Z-Image-Engineer）生成 storyboard.json
//	S3 配音    调用 IndexTTS 2.5 CLI batch，每个镜头生成一个 wav
//	S4 生图    调用 Ming-Image sd-server（:1235），每个镜头生成一张 png
//	S5 字幕    按 wav 实测时长生成 .srt 与 timeline.json
//	S6 数据库  把项目/章节/镜头记录到默认 SQLite 数据库（结构与旧项目一致）
//	S7 剪映    按 timeline.json 生成剪映草稿并安装到本机剪映（可一键打开）
package pipeline

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// 阶段名
const (
	StagePrepare    = "S1_prepare"
	StageStoryboard = "S2_storyboard"
	StageTTS        = "S3_tts"
	StageImages     = "S4_images"
	StageSubtitles  = "S5_subtitles"
	StageDatabase   = "S6_database"
	StageJianying   = "S7_jianying"
)

// StageOrder 阶段执行顺序
var StageOrder = []string{StagePrepare, StageStoryboard, StageTTS, StageImages, StageSubtitles, StageDatabase, StageJianying}

// StageStatus 阶段状态
const (
	StatusPending = "pending"
	StatusRunning = "running"
	StatusDone    = "done"
	StatusFailed  = "failed"
	StatusSkipped = "skipped"
)

// Shot 一个分镜镜头
type Shot struct {
	ID           int     `json:"id"`
	Narration    string  `json:"narration"`
	ImagePrompt  string  `json:"image_prompt"`
	Negative     string  `json:"negative,omitempty"`
	Emotion      string  `json:"emotion,omitempty"`
	Seed         int     `json:"seed"`
	DurationHint float64 `json:"duration_hint,omitempty"`
}

// Storyboard 分镜脚本（storyboard.json）
type Storyboard struct {
	Chapter     string `json:"chapter"`
	Title       string `json:"title,omitempty"`
	StyleHint   string `json:"style_hint,omitempty"`
	StylePrefix string `json:"style_prefix,omitempty"`
	Shots       []Shot `json:"shots"`
	GeneratedAt string `json:"generated_at,omitempty"`
	Model       string `json:"model,omitempty"`
}

// StageState 阶段状态记录
type StageState struct {
	Status     string   `json:"status"`
	StartedAt  string   `json:"started_at,omitempty"`
	FinishedAt string   `json:"finished_at,omitempty"`
	DurationMs int64    `json:"duration_ms,omitempty"`
	ParamsHash string   `json:"params_hash,omitempty"`
	Artifacts  []string `json:"artifacts,omitempty"`
	Message    string   `json:"message,omitempty"`
	Error      string   `json:"error,omitempty"`
}

// TTSState 单镜头配音状态
type TTSState struct {
	Status      string  `json:"status"`
	File        string  `json:"file,omitempty"`
	DurationSec float64 `json:"duration_sec,omitempty"`
	ParamsHash  string  `json:"params_hash,omitempty"`
	ElapsedMs   int64   `json:"elapsed_ms,omitempty"`
	Error       string  `json:"error,omitempty"`
}

// ImageState 单镜头生图状态
type ImageState struct {
	Status     string `json:"status"`
	File       string `json:"file,omitempty"`
	Seed       int    `json:"seed,omitempty"`
	Size       string `json:"size,omitempty"`
	ParamsHash string `json:"params_hash,omitempty"`
	ElapsedMs  int64  `json:"elapsed_ms,omitempty"`
	JobID      string `json:"job_id,omitempty"`
	Error      string `json:"error,omitempty"`
}

// ShotState 单镜头各阶段状态
type ShotState struct {
	TTS   *TTSState   `json:"tts,omitempty"`
	Image *ImageState `json:"image,omitempty"`
}

// Manifest 章节流水线状态（manifest.json）
type Manifest struct {
	Version     int                    `json:"version"`
	Chapter     string                 `json:"chapter"`
	ChapterPath string                 `json:"chapter_path"`
	OutputDir   string                 `json:"output_dir"`
	UpdatedAt   string                 `json:"updated_at"`
	Stages      map[string]*StageState `json:"stages"`
	Shots       map[string]*ShotState  `json:"shots"`
}

// NewManifest 创建空 manifest
func NewManifest(chapter, chapterPath, outputDir string) *Manifest {
	return &Manifest{
		Version:     1,
		Chapter:     chapter,
		ChapterPath: chapterPath,
		OutputDir:   outputDir,
		Stages:      map[string]*StageState{},
		Shots:       map[string]*ShotState{},
	}
}

// LoadManifest 从文件读取 manifest；不存在时返回空 manifest
func LoadManifest(path, chapter, chapterPath, outputDir string) (*Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return NewManifest(chapter, chapterPath, outputDir), nil
		}
		return nil, err
	}
	m := &Manifest{}
	if err := json.Unmarshal(data, m); err != nil {
		// 损坏的 manifest 直接重建，不阻塞流水线
		return NewManifest(chapter, chapterPath, outputDir), nil
	}
	if m.Stages == nil {
		m.Stages = map[string]*StageState{}
	}
	if m.Shots == nil {
		m.Shots = map[string]*ShotState{}
	}
	m.Chapter = chapter
	m.ChapterPath = chapterPath
	m.OutputDir = outputDir
	return m, nil
}

// Save 原子写入 manifest
func (m *Manifest) Save(path string) error {
	m.UpdatedAt = time.Now().Format(time.RFC3339)
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Stage 获取（必要时创建）阶段状态
func (m *Manifest) Stage(name string) *StageState {
	if m.Stages[name] == nil {
		m.Stages[name] = &StageState{Status: StatusPending}
	}
	return m.Stages[name]
}

// ShotState 获取（必要时创建）镜头状态
func (m *Manifest) ShotState(id int) *ShotState {
	key := fmt.Sprintf("%d", id)
	if m.Shots[key] == nil {
		m.Shots[key] = &ShotState{}
	}
	return m.Shots[key]
}

// HashStrings 计算参数指纹，用于判断产物是否可复用
func HashStrings(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// FileExists 判断文件存在且非空
func FileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir() && info.Size() > 0
}

// Event 流水线进度事件
type Event struct {
	Stage    string  `json:"stage"`
	Status   string  `json:"status"` // start | progress | done | skip | failed | info
	Message  string  `json:"message,omitempty"`
	ShotID   int     `json:"shot_id,omitempty"`
	Total    int     `json:"total,omitempty"`
	Current  int     `json:"current,omitempty"`
	Fraction float64 `json:"fraction,omitempty"`
}
