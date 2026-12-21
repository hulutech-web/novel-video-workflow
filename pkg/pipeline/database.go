package pipeline

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/viper"
	"go.uber.org/zap"
	"gorm.io/gorm"

	"novel-video-workflow/pkg/database"
	"novel-video-workflow/pkg/tools/subtitle"
)

// loadTimelineFile 读取 timeline.json（当本次未执行 S5 时从文件恢复时间轴）
func loadTimelineFile(outDir string, current []subtitle.ShotTiming) ([]subtitle.ShotTiming, error) {
	if len(current) > 0 {
		return current, nil
	}
	path := filepath.Join(outDir, "timeline.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取 timeline.json 失败（请先完成 S5 字幕阶段）: %w", err)
	}
	var tl struct {
		Shots []subtitle.ShotTiming `json:"shots"`
	}
	if err := json.Unmarshal(data, &tl); err != nil {
		return nil, fmt.Errorf("解析 timeline.json 失败: %w", err)
	}
	if len(tl.Shots) == 0 {
		return nil, fmt.Errorf("timeline.json 中没有镜头")
	}
	return tl.Shots, nil
}

// chapterTitleFromContent 从正文首行提取章节标题（如 "第2章"），否则回退到 opts.Title / 章节名
func chapterTitleFromContent(content, fallback string) string {
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if isChapterHeading(line) {
			return line
		}
		break
	}
	if fallback != "" {
		return fallback
	}
	return "未命名章节"
}

// resolveDBPath 获取默认 SQLite 数据库路径（config.yaml 的 database.path）
func resolveDBPath() string {
	p := viper.GetString("database.path")
	if p == "" {
		p = "./db.sqlite"
	}
	if !filepath.IsAbs(p) {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
	}
	return p
}

// runDatabase S6：把本次流水线结果记录到默认 SQLite 数据库
// 结构沿用旧项目：Project(小说名) -> Chapter(章节) -> Scene(每个镜头一条)
func (r *Runner) runDatabase(info *chapterInfo, outDir string, m *Manifest, sb *Storyboard, timeline []subtitle.ShotTiming, opts RunOptions, result *RunResult) error {
	start := time.Now()
	st := m.Stage(StageDatabase)
	st.Status = StatusRunning
	st.StartedAt = start.Format(time.RFC3339)
	st.Error = ""
	r.emit(Event{Stage: StageDatabase, Status: "start", Message: "记录到数据库"})

	dbPath := resolveDBPath()
	if err := database.InitDB(dbPath); err != nil {
		st.Status = StatusFailed
		st.Error = err.Error()
		r.emit(Event{Stage: StageDatabase, Status: "failed", Message: err.Error()})
		return fmt.Errorf("初始化数据库失败: %w", err)
	}
	db := database.DB
	if db == nil {
		err := fmt.Errorf("数据库未初始化")
		st.Status = StatusFailed
		st.Error = err.Error()
		return err
	}

	novel := info.Novel
	if novel == "" {
		novel = "未分类"
	}
	title := chapterTitleFromContent(info.Content, opts.Title)
	if opts.Title != "" {
		title = opts.Title
	}

	// 1. 项目：按名称查找或创建（与旧项目结构一致）
	var project database.Project
	err := db.Where("name = ?", novel).First(&project).Error
	if err == gorm.ErrRecordNotFound {
		project = database.Project{
			Name:         novel,
			Description:  fmt.Sprintf("项目%s的一键出片工作流", novel),
			GlobalPrompt: r.cfg.Pipeline.StyleHint,
		}
		if err := db.Create(&project).Error; err != nil {
			st.Status = StatusFailed
			st.Error = err.Error()
			return fmt.Errorf("创建项目记录失败: %w", err)
		}
	} else if err != nil {
		st.Status = StatusFailed
		st.Error = err.Error()
		return fmt.Errorf("查询项目记录失败: %w", err)
	}

	// 2. 章节：按 project_id + title 查找或创建
	var chapter database.Chapter
	err = db.Where("project_id = ? AND title = ?", project.ID, title).First(&chapter).Error
	styleHint := opts.Style
	if styleHint == "" {
		styleHint = r.cfg.Pipeline.StyleHint
	}
	if err == gorm.ErrRecordNotFound {
		chapter = database.Chapter{ProjectID: project.ID, Title: title, Content: info.Content}
		if err := db.Create(&chapter).Error; err != nil {
			st.Status = StatusFailed
			st.Error = err.Error()
			return fmt.Errorf("创建章节记录失败: %w", err)
		}
	} else if err != nil {
		st.Status = StatusFailed
		st.Error = err.Error()
		return fmt.Errorf("查询章节记录失败: %w", err)
	}

	// 收集镜头图片/音频路径
	tlByShot := make(map[int]subtitle.ShotTiming, len(timeline))
	for _, t := range timeline {
		tlByShot[t.ShotID] = t
	}
	imagePaths := make([]string, 0, len(sb.Shots))
	for _, shot := range sb.Shots {
		img := filepath.Join(outDir, "images", shotFileName(shot.ID, "png"))
		if FileExists(img) {
			imagePaths = append(imagePaths, img)
		}
	}
	imagePathsJSON, _ := json.Marshal(imagePaths)
	workflowParams := map[string]any{
		"pipeline":      "new",
		"chapter_path":  info.SourceFile,
		"output_dir":    outDir,
		"style_hint":    styleHint,
		"shots":         len(sb.Shots),
		"size":          opts.Size,
		"lm_model":      r.cfg.Services.LMStudio.Model,
		"tts":           "indextts2.5-batch",
		"image_engine":  "mingimage-sd-server",
		"audio_dir":     filepath.Join(outDir, "audio"),
		"images_dir":    filepath.Join(outDir, "images"),
		"srt_file":      filepath.Join(outDir, info.Chapter+".srt"),
		"timeline_file": filepath.Join(outDir, "timeline.json"),
	}
	wpJSON, _ := json.Marshal(workflowParams)

	chapterUpdates := map[string]any{
		"content":         info.Content,
		"prompt":          styleHint,
		"image_paths":     string(imagePathsJSON),
		"workflow_params": string(wpJSON),
	}
	if err := db.Model(&database.Chapter{}).Where("id = ?", chapter.ID).Updates(chapterUpdates).Error; err != nil {
		st.Status = StatusFailed
		st.Error = err.Error()
		return fmt.Errorf("更新章节记录失败: %w", err)
	}

	// 3. 场景：删除该章节旧场景后按镜头重建
	if err := db.Unscoped().Where("chapter_id = ?", chapter.ID).Delete(&database.Scene{}).Error; err != nil {
		st.Status = StatusFailed
		st.Error = err.Error()
		return fmt.Errorf("清理旧场景记录失败: %w", err)
	}
	now := time.Now()
	sceneCount := 0
	for _, shot := range sb.Shots {
		tl := tlByShot[shot.ID]
		imgPath := filepath.Join(outDir, "images", shotFileName(shot.ID, "png"))
		audioPath := filepath.Join(outDir, "audio", shotFileName(shot.ID, "wav"))
		hasImg := FileExists(imgPath)
		hasAudio := FileExists(audioPath)
		status := "pending"
		if hasImg && hasAudio {
			status = "completed"
		} else if hasImg || hasAudio {
			status = "processing"
		}

		finalPrompt := buildFinalPrompt(sb.StylePrefix, shot.ImagePrompt, r.cfg.Services.MingImage.PromptSuffix)
		segInfo := "分镜信息: " + shot.Narration
		drawConfig, _ := json.Marshal(map[string]any{
			"engine":     "mingimage",
			"model":      "Ming-Image-0.2-Ling-Mini-2.0-Q4_K_M",
			"size":       opts.Size,
			"seed":       shot.Seed,
			"steps":      r.cfg.Services.MingImage.Steps,
			"flow_shift": r.cfg.Services.MingImage.FlowShift,
			"cfg_scale":  r.cfg.Services.MingImage.CFGScale,
			"sampler":    r.cfg.Services.MingImage.Sampler,
			"scheduler":  r.cfg.Services.MingImage.Scheduler,
			"prompt":     finalPrompt,
			"negative":   shot.Negative,
		})
		drawResult, _ := json.Marshal(map[string]any{
			"success":    hasImg,
			"image_file": imgPath,
			"engine":     "mingimage",
		})
		details := map[string]any{
			"pipeline":     "new",
			"stage":        "S4_images",
			"style_prefix": sb.StylePrefix,
			"image_prompt": shot.ImagePrompt,
			"negative":     shot.Negative,
			"narration":    shot.Narration,
			"timing": map[string]any{
				"start_ms":     tl.StartMs,
				"end_ms":       tl.EndMs,
				"duration_sec": tl.Duration.Seconds(),
			},
		}
		if ss := m.Shots[fmt.Sprintf("%d", shot.ID)]; ss != nil {
			if ss.Image != nil {
				details["image_state"] = ss.Image
			}
			if ss.TTS != nil {
				details["tts_state"] = ss.TTS
			}
		}
		detailsJSON, _ := json.Marshal(details)

		scene := database.Scene{
			Title:            fmt.Sprintf("场景 %d", shot.ID),
			Description:      shot.Narration,
			Prompt:           finalPrompt,
			SegmentationInfo: segInfo,
			OriginalText:     info.Content,
			PromptResponse:   shot.ImagePrompt,
			ImageConfig:      string(drawConfig),
			ImageResult:      string(drawResult),
			ChapterID:        chapter.ID,
			ImageURL:         imgPath,
			AudioURL:         audioPath,
			RetryCount:       0,
			Sort:             shot.ID,
			WorkflowDetails:  string(detailsJSON),
			Status:           status,
			StartTime:        now,
			EndTime:          now,
		}
		if !hasImg {
			scene.ImageURL = ""
		}
		if !hasAudio {
			scene.AudioURL = ""
		}
		if err := db.Create(&scene).Error; err != nil {
			st.Status = StatusFailed
			st.Error = err.Error()
			return fmt.Errorf("创建场景记录失败(镜头 %d): %w", shot.ID, err)
		}
		sceneCount++
	}

	result.DBProjectID = project.ID
	result.DBChapterID = chapter.ID
	result.DBSceneCount = sceneCount

	st.Status = StatusDone
	st.FinishedAt = time.Now().Format(time.RFC3339)
	st.DurationMs = time.Since(start).Milliseconds()
	st.Artifacts = []string{dbPath}
	st.Message = fmt.Sprintf("项目 %s / 章节 %s / %d 个场景", project.Name, title, sceneCount)
	r.logger.Info("S6 数据库记录完成",
		zap.String("db", dbPath), zap.String("project", project.Name),
		zap.String("chapter", title), zap.Int("scenes", sceneCount))
	r.emit(Event{Stage: StageDatabase, Status: "done", Message: st.Message})
	return nil
}
