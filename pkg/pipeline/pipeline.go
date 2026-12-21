package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"go.uber.org/zap"

	"novel-video-workflow/pkg/config"
	"novel-video-workflow/pkg/tools/indextts2"
	"novel-video-workflow/pkg/tools/lmstudio"
	"novel-video-workflow/pkg/tools/mingimage"
	"novel-video-workflow/pkg/tools/subtitle"
)

// Runner 新工作流执行器
type Runner struct {
	cfg    *config.Config
	logger *zap.Logger
	lm     *lmstudio.Client
	img    *mingimage.Client
	tts    *indextts2.CLIRunner

	// OnEvent 进度回调（可选）
	OnEvent func(Event)
}

// NewRunner 创建执行器
func NewRunner(cfg *config.Config, logger *zap.Logger) *Runner {
	if logger == nil {
		logger = zap.NewNop()
	}
	return &Runner{
		cfg:    cfg,
		logger: logger,
		lm:     lmstudio.NewClient(cfg.Services.LMStudio, logger),
		img:    mingimage.NewClient(cfg.Services.MingImage, logger),
		tts:    indextts2.NewCLIRunner(cfg.Services.IndexTTS, logger),
	}
}

// RunOptions 运行参数
type RunOptions struct {
	ChapterPath  string // 章节 txt 文件，或包含 txt 的目录
	OutputDir    string // 输出目录（默认 output/<小说>/<章节>）
	Title        string
	Style        string // 覆盖 pipeline.style_hint
	Shots        int    // 覆盖自动镜头数
	Size         string // draft | final | WxH
	Voice        string // 覆盖参考音频
	From         string // 起始阶段：S1..S7 或阶段全名
	To           string // 结束阶段
	Force        bool   // 忽略已完成状态，强制重做
	SkipDatabase bool   // 跳过 S6 数据库记录
}

// RunResult 运行结果
type RunResult struct {
	Chapter              string                `json:"chapter"`
	OutputDir            string                `json:"output_dir"`
	StagesRun            []string              `json:"stages_run"`
	Storyboard           *Storyboard           `json:"storyboard,omitempty"`
	Timeline             []subtitle.ShotTiming `json:"timeline,omitempty"`
	SRTFile              string                `json:"srt_file,omitempty"`
	TimelineFile         string                `json:"timeline_file,omitempty"`
	Manifest             *Manifest             `json:"manifest,omitempty"`
	JianyingProjectDir   string                `json:"jianying_project_dir,omitempty"`
	JianyingInstalledDir string                `json:"jianying_installed_dir,omitempty"`
	DBProjectID          uint                  `json:"db_project_id,omitempty"`
	DBChapterID          uint                  `json:"db_chapter_id,omitempty"`
	DBSceneCount         int                   `json:"db_scene_count,omitempty"`
}

func (r *Runner) emit(ev Event) {
	if r.OnEvent != nil {
		r.OnEvent(ev)
	}
}

// stageIndex 把 "S1" / "S1_prepare" 等解析为阶段下标，无法识别返回 -1
func stageIndex(name string) int {
	name = strings.TrimSpace(name)
	if name == "" {
		return -1
	}
	upper := strings.ToUpper(name)
	for i, st := range StageOrder {
		if strings.EqualFold(st, name) || strings.HasPrefix(strings.ToUpper(st), upper) {
			return i
		}
	}
	return -1
}

type chapterInfo struct {
	Chapter     string
	Novel       string
	ChapterDir  string
	SourceFile  string
	Content     string
	ContentHash string
}

// resolveChapter 解析章节输入（文件或目录）
func resolveChapter(path string) (*chapterInfo, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, fmt.Errorf("章节路径不存在: %s", abs)
	}
	var txtFile, chapterDir, chapterName string
	if info.IsDir() {
		chapterDir = abs
		chapterName = filepath.Base(abs)
		entries, err := os.ReadDir(abs)
		if err != nil {
			return nil, err
		}
		// 优先同名 txt，其次第一个 txt
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".txt") {
				continue
			}
			if txtFile == "" {
				txtFile = filepath.Join(abs, e.Name())
			}
			if strings.TrimSuffix(e.Name(), filepath.Ext(e.Name())) == chapterName {
				txtFile = filepath.Join(abs, e.Name())
				break
			}
		}
		if txtFile == "" {
			return nil, fmt.Errorf("目录中没有 txt 文件: %s", abs)
		}
	} else {
		txtFile = abs
		chapterDir = filepath.Dir(abs)
		chapterName = strings.TrimSuffix(filepath.Base(abs), filepath.Ext(abs))
	}
	novel := filepath.Base(filepath.Dir(chapterDir))
	if novel == "." || novel == string(filepath.Separator) || novel == "input" || novel == chapterDir {
		novel = ""
	}
	data, err := os.ReadFile(txtFile)
	if err != nil {
		return nil, fmt.Errorf("读取章节文本失败: %w", err)
	}
	content := strings.TrimSpace(string(data))
	if content == "" {
		return nil, fmt.Errorf("章节文本为空: %s", txtFile)
	}
	return &chapterInfo{
		Chapter:     chapterName,
		Novel:       novel,
		ChapterDir:  chapterDir,
		SourceFile:  txtFile,
		Content:     content,
		ContentHash: HashStrings(content),
	}, nil
}

// Run 执行流水线
func (r *Runner) Run(ctx context.Context, opts RunOptions) (*RunResult, error) {
	if strings.TrimSpace(opts.ChapterPath) == "" {
		return nil, fmt.Errorf("缺少 chapter_path")
	}
	info, err := resolveChapter(opts.ChapterPath)
	if err != nil {
		return nil, err
	}

	outDir := opts.OutputDir
	if outDir == "" {
		base := r.cfg.Pipeline.OutputDir
		if info.Novel != "" {
			base = filepath.Join(base, info.Novel)
		}
		outDir = filepath.Join(base, info.Chapter)
	}
	absOut, err := filepath.Abs(outDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(absOut, 0o755); err != nil {
		return nil, err
	}

	fromIdx, toIdx := 0, len(StageOrder)-1
	if opts.From != "" {
		if idx := stageIndex(opts.From); idx >= 0 {
			fromIdx = idx
		} else {
			return nil, fmt.Errorf("无法识别的起始阶段 %q（可用 S1..S7）", opts.From)
		}
	}
	if opts.To != "" {
		if idx := stageIndex(opts.To); idx >= 0 {
			toIdx = idx
		} else {
			return nil, fmt.Errorf("无法识别的结束阶段 %q（可用 S1..S7）", opts.To)
		}
	}
	if fromIdx > toIdx {
		return nil, fmt.Errorf("起始阶段晚于结束阶段")
	}

	manifestPath := filepath.Join(absOut, "manifest.json")
	manifest, err := LoadManifest(manifestPath, info.Chapter, info.SourceFile, absOut)
	if err != nil {
		return nil, err
	}

	result := &RunResult{Chapter: info.Chapter, OutputDir: absOut, Manifest: manifest}
	r.logger.Info("流水线开始",
		zap.String("chapter", info.Chapter),
		zap.String("output", absOut),
		zap.String("from", StageOrder[fromIdx]),
		zap.String("to", StageOrder[toIdx]),
		zap.Bool("force", opts.Force))

	var storyboard *Storyboard
	loadStoryboard := func() (*Storyboard, error) {
		if storyboard != nil {
			return storyboard, nil
		}
		sb, err := loadStoryboardFile(filepath.Join(absOut, "storyboard.json"))
		if err != nil {
			return nil, err
		}
		storyboard = sb
		return sb, nil
	}

	for i := fromIdx; i <= toIdx; i++ {
		stage := StageOrder[i]
		result.StagesRun = append(result.StagesRun, stage)
		var stageErr error
		switch stage {
		case StagePrepare:
			stageErr = r.runPrepare(info, absOut, manifest, opts)
		case StageStoryboard:
			storyboard, stageErr = r.runStoryboard(ctx, info, absOut, manifest, opts)
		case StageTTS:
			if storyboard, stageErr = loadStoryboard(); stageErr == nil {
				stageErr = r.runTTS(ctx, info, absOut, manifest, storyboard, opts)
			}
		case StageImages:
			if storyboard, stageErr = loadStoryboard(); stageErr == nil {
				stageErr = r.runImages(ctx, info, absOut, manifest, storyboard, opts)
			}
		case StageSubtitles:
			if storyboard, stageErr = loadStoryboard(); stageErr == nil {
				result.Timeline, result.SRTFile, result.TimelineFile, stageErr = r.runSubtitles(info, absOut, manifest, storyboard)
			}
		case StageDatabase:
			if opts.SkipDatabase {
				manifest.Stage(StageDatabase).Status = StatusSkipped
				manifest.Stage(StageDatabase).Message = "已跳过数据库记录"
				r.emit(Event{Stage: StageDatabase, Status: "skip", Message: "已跳过数据库记录"})
				break
			}
			if storyboard, stageErr = loadStoryboard(); stageErr == nil {
				var tl []subtitle.ShotTiming
				tl, stageErr = loadTimelineFile(absOut, result.Timeline)
				if stageErr == nil {
					result.Timeline = tl
					stageErr = r.runDatabase(info, absOut, manifest, storyboard, tl, opts, result)
				}
			}
		case StageJianying:
			stageErr = r.runJianying(info, absOut, manifest, result)
		}
		if saveErr := manifest.Save(manifestPath); saveErr != nil {
			r.logger.Error("保存 manifest 失败", zap.Error(saveErr))
		}
		if stageErr != nil {
			return result, stageErr
		}
	}

	result.Storyboard = storyboard
	result.Manifest = manifest
	if result.SRTFile == "" {
		if p := filepath.Join(absOut, info.Chapter+".srt"); FileExists(p) {
			result.SRTFile = p
		}
	}
	return result, nil
}

// ---------------------------------------------------------------------------
// S1 prepare
// ---------------------------------------------------------------------------

func (r *Runner) runPrepare(info *chapterInfo, outDir string, m *Manifest, opts RunOptions) error {
	start := time.Now()
	st := m.Stage(StagePrepare)
	st.Status = StatusRunning
	st.StartedAt = start.Format(time.RFC3339)
	st.Error = ""
	r.emit(Event{Stage: StagePrepare, Status: "start", Message: "准备章节内容"})

	contentPath := filepath.Join(outDir, "content.txt")
	if err := os.WriteFile(contentPath, []byte(info.Content), 0o644); err != nil {
		st.Status = StatusFailed
		st.Error = err.Error()
		return fmt.Errorf("写入 content.txt 失败: %w", err)
	}
	title := opts.Title
	if title == "" {
		title = info.Chapter
	}
	chapterMeta := map[string]any{
		"chapter":     info.Chapter,
		"title":       title,
		"novel":       info.Novel,
		"source_file": info.SourceFile,
		"char_count":  utf8.RuneCountInString(info.Content),
		"updated_at":  time.Now().Format(time.RFC3339),
	}
	metaData, _ := json.MarshalIndent(chapterMeta, "", "  ")
	_ = os.WriteFile(filepath.Join(outDir, "chapter.json"), metaData, 0o644)

	st.Status = StatusDone
	st.FinishedAt = time.Now().Format(time.RFC3339)
	st.DurationMs = time.Since(start).Milliseconds()
	st.ParamsHash = info.ContentHash
	st.Artifacts = []string{"content.txt", "chapter.json"}
	st.Message = fmt.Sprintf("%d 字", utf8.RuneCountInString(info.Content))
	r.emit(Event{Stage: StagePrepare, Status: "done", Message: st.Message})
	return nil
}

// ---------------------------------------------------------------------------
// S2 storyboard
// ---------------------------------------------------------------------------

func loadStoryboardFile(path string) (*Storyboard, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取 storyboard.json 失败: %w", err)
	}
	var sb Storyboard
	if err := json.Unmarshal(data, &sb); err != nil {
		return nil, fmt.Errorf("解析 storyboard.json 失败: %w", err)
	}
	normalizeStoryboard(&sb)
	if len(sb.Shots) == 0 {
		return nil, fmt.Errorf("storyboard.json 中没有镜头")
	}
	return &sb, nil
}

func (r *Runner) runStoryboard(ctx context.Context, info *chapterInfo, outDir string, m *Manifest, opts RunOptions) (*Storyboard, error) {
	start := time.Now()
	st := m.Stage(StageStoryboard)
	sbPath := filepath.Join(outDir, "storyboard.json")

	styleHint := opts.Style
	if styleHint == "" {
		styleHint = r.cfg.Pipeline.StyleHint
	}
	pc := r.cfg.Pipeline
	paramsHash := HashStrings(storyboardPromptVersion, info.ContentHash, styleHint,
		fmt.Sprintf("shots=%d", opts.Shots),
		fmt.Sprintf("density=%.2f/%d/%d", pc.ImagesPer100Chars, pc.MinShots, pc.MaxShots),
		r.cfg.Services.LMStudio.Model)

	if !opts.Force && st.Status == StatusDone && st.ParamsHash == paramsHash && FileExists(sbPath) {
		sb, err := loadStoryboardFile(sbPath)
		if err == nil {
			r.logger.Info("S2 分镜已存在且参数未变，跳过", zap.Int("shots", len(sb.Shots)))
			r.emit(Event{Stage: StageStoryboard, Status: "skip", Message: fmt.Sprintf("复用已有分镜（%d 个镜头）", len(sb.Shots))})
			return sb, nil
		}
	}

	st.Status = StatusRunning
	st.StartedAt = start.Format(time.RFC3339)
	st.Error = ""
	st.ParamsHash = paramsHash
	r.emit(Event{Stage: StageStoryboard, Status: "start", Message: "切分镜头并调用 LM Studio 生成绘图提示词"})

	if err := r.lm.Health(ctx); err != nil {
		st.Status = StatusFailed
		st.Error = err.Error()
		return nil, fmt.Errorf("LM Studio 不可用: %w", err)
	}

	title := opts.Title
	if title == "" {
		title = info.Chapter
	}
	target := computeTargetShots(utf8.RuneCountInString(info.Content), opts.Shots, pc.MinShots, pc.MaxShots, pc.ImagesPer100Chars)
	narrations := segmentNarration(info.Content, target)
	if len(narrations) == 0 {
		st.Status = StatusFailed
		st.Error = "章节内容为空，无法切分镜头"
		return nil, fmt.Errorf("章节内容为空，无法切分镜头")
	}

	stylePrefix := buildStylePrefix(styleHint, info.Content)
	gender := detectProtagonistGender(info.Content)
	merged := &Storyboard{StylePrefix: stylePrefix, Shots: make([]Shot, 0, len(narrations))}
	for i, narration := range narrations {
		r.emit(Event{
			Stage:   StageStoryboard,
			Status:  "progress",
			Message: fmt.Sprintf("生成绘图提示词 %d/%d", i+1, len(narrations)),
			Current: i + 1,
			Total:   len(narrations),
		})
		prevContext := ""
		if i > 0 {
			prevContext = preview(narrations[i-1], 80)
		}
		imagePrompt, err := r.generateImagePrompt(ctx, narration, prevContext, stylePrefix, gender)
		if err != nil {
			st.Status = StatusFailed
			st.Error = err.Error()
			r.emit(Event{Stage: StageStoryboard, Status: "failed", Message: err.Error()})
			return nil, err
		}
		merged.Shots = append(merged.Shots, Shot{
			ID:          i + 1,
			Narration:   narration,
			ImagePrompt: imagePrompt,
			Negative:    negativePromptDefault,
		})
		r.logger.Info("镜头提示词完成",
			zap.Int("shot", i+1),
			zap.Int("narration_chars", utf8.RuneCountInString(narration)))
	}

	normalizeStoryboard(merged)
	merged.Chapter = info.Chapter
	merged.Title = title
	merged.StyleHint = styleHint
	merged.Model = r.cfg.Services.LMStudio.Model
	merged.GeneratedAt = time.Now().Format(time.RFC3339)
	for i := range merged.Shots {
		merged.Shots[i].Seed = pc.SeedBase + merged.Shots[i].ID
	}

	data, err := json.MarshalIndent(merged, "", "  ")
	if err != nil {
		st.Status = StatusFailed
		st.Error = err.Error()
		return nil, err
	}
	if err := os.WriteFile(sbPath, data, 0o644); err != nil {
		st.Status = StatusFailed
		st.Error = err.Error()
		return nil, fmt.Errorf("写入 storyboard.json 失败: %w", err)
	}

	st.Status = StatusDone
	st.FinishedAt = time.Now().Format(time.RFC3339)
	st.DurationMs = time.Since(start).Milliseconds()
	st.Artifacts = []string{"storyboard.json"}
	st.Message = fmt.Sprintf("%d 个镜头", len(merged.Shots))
	r.logger.Info("S2 分镜完成", zap.Int("shots", len(merged.Shots)), zap.Duration("elapsed", time.Since(start)))
	r.emit(Event{Stage: StageStoryboard, Status: "done", Message: st.Message, Total: len(merged.Shots), Current: len(merged.Shots), Fraction: 1})
	return merged, nil
}

// ---------------------------------------------------------------------------
// S3 TTS
// ---------------------------------------------------------------------------

func (r *Runner) resolveVoice(opts RunOptions) (string, error) {
	voice := opts.Voice
	if voice == "" {
		voice = r.cfg.Pipeline.ReferenceAudio
	}
	abs, err := filepath.Abs(voice)
	if err != nil {
		return "", err
	}
	if !FileExists(abs) {
		return "", fmt.Errorf("参考音频不存在: %s", abs)
	}
	return abs, nil
}

func shotFileName(shotID int, ext string) string {
	return fmt.Sprintf("shot_%03d.%s", shotID, ext)
}

func (r *Runner) runTTS(ctx context.Context, info *chapterInfo, outDir string, m *Manifest, sb *Storyboard, opts RunOptions) error {
	start := time.Now()
	st := m.Stage(StageTTS)
	voice, err := r.resolveVoice(opts)
	if err != nil {
		st.Status = StatusFailed
		st.Error = err.Error()
		return err
	}

	st.Status = StatusRunning
	st.StartedAt = start.Format(time.RFC3339)
	st.Error = ""
	r.emit(Event{Stage: StageTTS, Status: "start", Message: fmt.Sprintf("IndexTTS 配音（%d 个镜头）", len(sb.Shots)), Total: len(sb.Shots)})

	audioDir := filepath.Join(outDir, "audio")
	if err := os.MkdirAll(audioDir, 0o755); err != nil {
		return err
	}

	var tasks []indextts2.BatchTask
	pendingIDs := make([]int, 0)
	skipped := 0
	for _, shot := range sb.Shots {
		wavPath := filepath.Join(audioDir, shotFileName(shot.ID, "wav"))
		hash := HashStrings("indextts2.5-batch-v1", shot.Narration, voice, r.cfg.Services.IndexTTS.Lang)
		ss := m.ShotState(shot.ID)
		if ss.TTS == nil {
			ss.TTS = &TTSState{}
		}
		if !opts.Force && ss.TTS.Status == StatusDone && ss.TTS.ParamsHash == hash && FileExists(wavPath) {
			// 已完成的镜头直接复用
			if d, err := subtitle.WavDuration(wavPath); err == nil {
				ss.TTS.DurationSec = d.Seconds()
				ss.TTS.File = filepath.ToSlash(filepath.Join("audio", shotFileName(shot.ID, "wav")))
			}
			skipped++
			continue
		}
		ss.TTS = &TTSState{Status: StatusPending, ParamsHash: hash}
		tasks = append(tasks, indextts2.BatchTask{
			Text:   shot.Narration,
			Voice:  voice,
			Output: wavPath,
		})
		pendingIDs = append(pendingIDs, shot.ID)
	}

	if len(tasks) == 0 {
		st.Status = StatusDone
		st.FinishedAt = time.Now().Format(time.RFC3339)
		st.Message = fmt.Sprintf("全部 %d 个镜头已存在，跳过", skipped)
		r.logger.Info("S3 配音全部复用已有结果", zap.Int("skipped", skipped))
		r.emit(Event{Stage: StageTTS, Status: "skip", Message: st.Message})
		return nil
	}

	r.logger.Info("S3 开始配音", zap.Int("pending", len(tasks)), zap.Int("skipped", skipped), zap.String("voice", voice))
	r.emit(Event{Stage: StageTTS, Status: "progress", Message: fmt.Sprintf("合成 %d 条（复用 %d 条），首次加载模型较慢…", len(tasks), skipped), Current: skipped, Total: len(sb.Shots)})

	batchFile := filepath.Join(outDir, "tasks.jsonl")
	// IndexTTS 在 MPS 上非常吃内存/GPU：串行执行（单个 batch 进程内逐条合成），
	// 并用跨进程锁避免两个流水线同时驱动 IndexTTS。
	release, lockErr := acquireLock("indextts", 30*time.Minute)
	if lockErr != nil {
		st.Status = StatusFailed
		st.Error = lockErr.Error()
		r.emit(Event{Stage: StageTTS, Status: "failed", Message: lockErr.Error()})
		return lockErr
	}
	defer release()

	batchStart := time.Now()
	batchErr := r.tts.BatchSynthesize(ctx, batchFile, tasks)
	elapsed := time.Since(batchStart).Milliseconds()

	if batchErr != nil {
		for _, id := range pendingIDs {
			ss := m.ShotState(id)
			if ss.TTS == nil {
				ss.TTS = &TTSState{}
			}
			ss.TTS.Status = StatusFailed
			ss.TTS.Error = batchErr.Error()
		}
		st.Status = StatusFailed
		st.Error = batchErr.Error()
		r.emit(Event{Stage: StageTTS, Status: "failed", Message: batchErr.Error()})
		return batchErr
	}

	// 校验产物并记录时长
	failed := 0
	for _, id := range pendingIDs {
		wavPath := filepath.Join(audioDir, shotFileName(id, "wav"))
		ss := m.ShotState(id)
		dur, err := subtitle.WavDuration(wavPath)
		if err != nil {
			ss.TTS.Status = StatusFailed
			ss.TTS.Error = err.Error()
			failed++
			r.logger.Warn("镜头配音产物缺失或无效", zap.Int("shot", id), zap.Error(err))
			continue
		}
		ss.TTS.Status = StatusDone
		ss.TTS.Error = ""
		ss.TTS.File = filepath.ToSlash(filepath.Join("audio", shotFileName(id, "wav")))
		ss.TTS.DurationSec = dur.Seconds()
		ss.TTS.ElapsedMs = elapsed
		r.emit(Event{Stage: StageTTS, Status: "progress", Message: fmt.Sprintf("镜头 %d 配音完成（%.1fs）", id, dur.Seconds()), ShotID: id, Total: len(sb.Shots), Current: skipped + 1})
	}

	st.FinishedAt = time.Now().Format(time.RFC3339)
	st.DurationMs = time.Since(start).Milliseconds()
	st.Artifacts = []string{"audio/", "tasks.jsonl"}
	if failed > 0 {
		st.Status = StatusFailed
		st.Error = fmt.Sprintf("%d 个镜头配音失败", failed)
		return fmt.Errorf("%d 个镜头配音失败", failed)
	}
	st.Status = StatusDone
	st.Message = fmt.Sprintf("完成 %d 条配音，复用 %d 条", len(pendingIDs), skipped)
	r.logger.Info("S3 配音完成", zap.Int("generated", len(pendingIDs)), zap.Duration("elapsed", time.Since(start)))
	r.emit(Event{Stage: StageTTS, Status: "done", Message: st.Message, Total: len(sb.Shots), Current: len(sb.Shots), Fraction: 1})
	return nil
}

// ---------------------------------------------------------------------------
// S4 images
// ---------------------------------------------------------------------------

func (r *Runner) resolveImageSize(opts RunOptions) (w, h int, sizeStr string, err error) {
	size := strings.ToLower(strings.TrimSpace(opts.Size))
	switch size {
	case "", "draft":
		sizeStr = r.cfg.Services.MingImage.DraftSize
	case "final":
		sizeStr = r.cfg.Services.MingImage.FinalSize
	default:
		sizeStr = size
	}
	parts := strings.Split(strings.ToLower(sizeStr), "x")
	if len(parts) != 2 {
		return 0, 0, "", fmt.Errorf("无效的图片尺寸 %q（应为 draft / final / WxH）", sizeStr)
	}
	w, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	h, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err1 != nil || err2 != nil || w <= 0 || h <= 0 {
		return 0, 0, "", fmt.Errorf("无效的图片尺寸 %q", sizeStr)
	}
	if w%16 != 0 || h%16 != 0 {
		return 0, 0, "", fmt.Errorf("Ming-Image 要求宽高为 16 的倍数，当前 %dx%d", w, h)
	}
	return w, h, fmt.Sprintf("%dx%d", w, h), nil
}

func buildFinalPrompt(stylePrefix, imagePrompt, suffix string) string {
	parts := make([]string, 0, 3)
	for _, p := range []string{stylePrefix, imagePrompt, suffix} {
		p = strings.Trim(strings.TrimSpace(p), ",， ")
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, ", ")
}

const defaultNegativePrompt = "text, watermark, logo, subtitles, extra fingers, deformed hands, blurry, low quality"

func (r *Runner) runImages(ctx context.Context, info *chapterInfo, outDir string, m *Manifest, sb *Storyboard, opts RunOptions) error {
	start := time.Now()
	st := m.Stage(StageImages)
	w, h, sizeStr, err := r.resolveImageSize(opts)
	if err != nil {
		st.Status = StatusFailed
		st.Error = err.Error()
		return err
	}
	mc := r.cfg.Services.MingImage

	st.Status = StatusRunning
	st.StartedAt = start.Format(time.RFC3339)
	st.Error = ""
	r.emit(Event{Stage: StageImages, Status: "start", Message: fmt.Sprintf("Ming-Image 生图（%d 张，%s）", len(sb.Shots), sizeStr), Total: len(sb.Shots)})

	imagesDir := filepath.Join(outDir, "images")
	if err := os.MkdirAll(imagesDir, 0o755); err != nil {
		return err
	}

	manifestPath := filepath.Join(outDir, "manifest.json")
	failedIDs := make([]int, 0)
	generated := 0
	skipped := 0
	healthChecked := false

	for i, shot := range sb.Shots {
		pngPath := filepath.Join(imagesDir, shotFileName(shot.ID, "png"))
		negative := shot.Negative
		if negative == "" {
			negative = defaultNegativePrompt
		}
		finalPrompt := buildFinalPrompt(sb.StylePrefix, shot.ImagePrompt, mc.PromptSuffix)
		seed := shot.Seed
		if seed == 0 {
			seed = r.cfg.Pipeline.SeedBase + shot.ID
		}
		hash := HashStrings(finalPrompt, negative, sizeStr, fmt.Sprintf("seed=%d", seed), fmt.Sprintf("steps=%d", mc.Steps),
			fmt.Sprintf("flow=%.2f", mc.FlowShift), fmt.Sprintf("cfg=%.2f", mc.CFGScale), mc.Sampler, mc.Scheduler)

		ss := m.ShotState(shot.ID)
		if ss.Image == nil {
			ss.Image = &ImageState{}
		}
		if !opts.Force && ss.Image.Status == StatusDone && ss.Image.ParamsHash == hash && FileExists(pngPath) {
			skipped++
			r.emit(Event{Stage: StageImages, Status: "progress", Message: fmt.Sprintf("镜头 %d 图片已存在，跳过", shot.ID), ShotID: shot.ID, Total: len(sb.Shots), Current: i + 1, Fraction: float64(i+1) / float64(len(sb.Shots))})
			continue
		}

		// 真正需要出图时才检查服务可用性（全部可复用时不需要 sd-server 在运行）
		if !healthChecked {
			if err := r.img.Health(ctx); err != nil {
				st.Status = StatusFailed
				st.Error = err.Error()
				return fmt.Errorf("Ming-Image 服务不可用: %w", err)
			}
			healthChecked = true
		}

		ss.Image = &ImageState{Status: StatusRunning, Seed: seed, Size: sizeStr, ParamsHash: hash}
		r.emit(Event{Stage: StageImages, Status: "progress", Message: fmt.Sprintf("生成镜头 %d/%d 图片…", i+1, len(sb.Shots)), ShotID: shot.ID, Total: len(sb.Shots), Current: i, Fraction: float64(i) / float64(len(sb.Shots))})

		req := mingimage.GenerateRequest{
			Prompt:    finalPrompt,
			Negative:  negative,
			Width:     w,
			Height:    h,
			Steps:     mc.Steps,
			FlowShift: mc.FlowShift,
			CFGScale:  mc.CFGScale,
			Sampler:   mc.Sampler,
			Scheduler: mc.Scheduler,
			Seed:      seed,
		}

		var res *mingimage.GenerateResult
		var genErr error
		for attempt := 1; attempt <= 2; attempt++ {
			attemptCtx, cancel := context.WithTimeout(ctx, mc.Timeout())
			shotID := shot.ID
			res, genErr = r.img.Generate(attemptCtx, req, func(stage string, completed, total int, unit string) {
				frac := float64(i) / float64(len(sb.Shots))
				if total > 0 {
					frac += (float64(completed) / float64(total)) / float64(len(sb.Shots))
				}
				r.emit(Event{
					Stage:    StageImages,
					Status:   "progress",
					Message:  fmt.Sprintf("镜头 %d：%s %d/%d %s", shotID, stage, completed, total, unit),
					ShotID:   shotID,
					Total:    len(sb.Shots),
					Current:  i,
					Fraction: frac,
				})
			})
			cancel()
			if genErr == nil {
				break
			}
			r.logger.Warn("镜头生图失败", zap.Int("shot", shot.ID), zap.Int("attempt", attempt), zap.Error(genErr))
			if attempt < 2 {
				select {
				case <-ctx.Done():
					genErr = ctx.Err()
					attempt = 2
				case <-time.After(2 * time.Second):
				}
			}
		}

		if genErr != nil {
			ss.Image.Status = StatusFailed
			ss.Image.Error = genErr.Error()
			failedIDs = append(failedIDs, shot.ID)
			_ = m.Save(manifestPath)
			r.emit(Event{Stage: StageImages, Status: "failed", Message: fmt.Sprintf("镜头 %d 生图失败: %v", shot.ID, genErr), ShotID: shot.ID})
			continue
		}
		if err := mingimage.SaveImage(res.ImageBase64, pngPath); err != nil {
			ss.Image.Status = StatusFailed
			ss.Image.Error = err.Error()
			failedIDs = append(failedIDs, shot.ID)
			_ = m.Save(manifestPath)
			continue
		}
		ss.Image.Status = StatusDone
		ss.Image.Error = ""
		ss.Image.File = filepath.ToSlash(filepath.Join("images", shotFileName(shot.ID, "png")))
		ss.Image.Seed = seed
		ss.Image.Size = sizeStr
		ss.Image.JobID = res.JobID
		ss.Image.ElapsedMs = res.Duration.Milliseconds()
		generated++
		// 每张图完成后立即落盘，支持中断后续跑
		_ = m.Save(manifestPath)
		r.logger.Info("镜头生图完成", zap.Int("shot", shot.ID), zap.Duration("elapsed", res.Duration))
		r.emit(Event{Stage: StageImages, Status: "progress", Message: fmt.Sprintf("镜头 %d 图片完成（%.0fs）", shot.ID, res.Duration.Seconds()), ShotID: shot.ID, Total: len(sb.Shots), Current: i + 1, Fraction: float64(i+1) / float64(len(sb.Shots))})
	}

	st.FinishedAt = time.Now().Format(time.RFC3339)
	st.DurationMs = time.Since(start).Milliseconds()
	st.Artifacts = []string{"images/"}
	if len(failedIDs) > 0 {
		st.Status = StatusFailed
		st.Error = fmt.Sprintf("镜头 %v 生图失败（已成功 %d 张，可重跑 S4 续跑）", failedIDs, generated+skipped)
		r.emit(Event{Stage: StageImages, Status: "failed", Message: st.Error})
		return fmt.Errorf("%s", st.Error)
	}
	st.Status = StatusDone
	st.Message = fmt.Sprintf("生成 %d 张，复用 %d 张（%s）", generated, skipped, sizeStr)
	r.logger.Info("S4 生图完成", zap.Int("generated", generated), zap.Int("skipped", skipped), zap.Duration("elapsed", time.Since(start)))
	r.emit(Event{Stage: StageImages, Status: "done", Message: st.Message, Total: len(sb.Shots), Current: len(sb.Shots), Fraction: 1})
	return nil
}

// ---------------------------------------------------------------------------
// S5 subtitles
// ---------------------------------------------------------------------------

func (r *Runner) runSubtitles(info *chapterInfo, outDir string, m *Manifest, sb *Storyboard) ([]subtitle.ShotTiming, string, string, error) {
	start := time.Now()
	st := m.Stage(StageSubtitles)
	st.Status = StatusRunning
	st.StartedAt = start.Format(time.RFC3339)
	st.Error = ""
	r.emit(Event{Stage: StageSubtitles, Status: "start", Message: "生成字幕与时间轴"})

	items := make([]subtitle.ShotTiming, 0, len(sb.Shots))
	missingAudio := make([]int, 0)
	for _, shot := range sb.Shots {
		wavPath := filepath.Join(outDir, "audio", shotFileName(shot.ID, "wav"))
		dur, err := subtitle.WavDuration(wavPath)
		if err != nil {
			missingAudio = append(missingAudio, shot.ID)
			continue
		}
		pngPath := filepath.Join(outDir, "images", shotFileName(shot.ID, "png"))
		imageRel := ""
		if FileExists(pngPath) {
			imageRel = filepath.ToSlash(filepath.Join("images", shotFileName(shot.ID, "png")))
		}
		items = append(items, subtitle.ShotTiming{
			ShotID:   shot.ID,
			Text:     shot.Narration,
			Audio:    filepath.ToSlash(filepath.Join("audio", shotFileName(shot.ID, "wav"))),
			Image:    imageRel,
			Duration: dur,
		})
	}
	if len(missingAudio) > 0 {
		st.Status = StatusFailed
		st.Error = fmt.Sprintf("镜头 %v 缺少配音文件，请先完成 S3", missingAudio)
		return nil, "", "", fmt.Errorf("%s", st.Error)
	}
	if len(items) == 0 {
		st.Status = StatusFailed
		st.Error = "没有可用的镜头音频"
		return nil, "", "", fmt.Errorf("%s", st.Error)
	}

	timeline := subtitle.BuildTimeline(items, r.cfg.Pipeline.SilenceMs)
	total := subtitle.TotalDuration(timeline)
	srtContent := subtitle.BuildSRT(timeline, r.cfg.Pipeline.MaxSubtitleCharsPerLine)
	srtPath := filepath.Join(outDir, info.Chapter+".srt")
	if err := subtitle.WriteSRT(srtPath, srtContent); err != nil {
		st.Status = StatusFailed
		st.Error = err.Error()
		return nil, "", "", fmt.Errorf("写入字幕失败: %w", err)
	}
	timelinePath := filepath.Join(outDir, "timeline.json")
	if err := subtitle.WriteTimeline(timelinePath, timeline, total); err != nil {
		st.Status = StatusFailed
		st.Error = err.Error()
		return nil, "", "", fmt.Errorf("写入 timeline.json 失败: %w", err)
	}

	st.Status = StatusDone
	st.FinishedAt = time.Now().Format(time.RFC3339)
	st.DurationMs = time.Since(start).Milliseconds()
	st.Artifacts = []string{info.Chapter + ".srt", "timeline.json"}
	st.Message = fmt.Sprintf("%d 条镜头，总时长 %.1fs", len(timeline), total.Seconds())
	r.logger.Info("S5 字幕完成", zap.Int("shots", len(timeline)), zap.Duration("total", total))
	r.emit(Event{Stage: StageSubtitles, Status: "done", Message: st.Message})
	return timeline, srtPath, timelinePath, nil
}
