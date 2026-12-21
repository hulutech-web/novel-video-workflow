package web_server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/spf13/viper"
	"go.uber.org/zap"

	"novel-video-workflow/pkg/broadcast"
	"novel-video-workflow/pkg/capcut"
	"novel-video-workflow/pkg/config"
	"novel-video-workflow/pkg/database"
	"novel-video-workflow/pkg/pipeline"
	"novel-video-workflow/pkg/tools/indextts2"
	"novel-video-workflow/pkg/tools/lmstudio"
	"novel-video-workflow/pkg/tools/mingimage"
)

// pipelineJob 记录一次 Web 触发的流水线任务
type pipelineJob struct {
	ID          string              `json:"id"`
	Chapter     string              `json:"chapter"`
	ChapterPath string              `json:"chapter_path"`
	OutputDir   string              `json:"output_dir"`
	Status      string              `json:"status"` // running | done | failed
	Error       string              `json:"error,omitempty"`
	StartedAt   string              `json:"started_at"`
	FinishedAt  string              `json:"finished_at,omitempty"`
	ElapsedMs   int64               `json:"elapsed_ms,omitempty"`
	StagesRun   []string            `json:"stages_run,omitempty"`
	Logs        []pipelineLogLine   `json:"logs"`
	Result      *pipeline.RunResult `json:"result,omitempty"`
}

type pipelineLogLine struct {
	Time    string `json:"time"`
	Stage   string `json:"stage"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

var (
	pipelineJobsMu sync.Mutex
	pipelineJobs   = map[string]*pipelineJob{}
	pipelineJobSeq int
)

func pipelineProjectRoot() string {
	wd, err := os.Getwd()
	if err != nil {
		return "."
	}
	if strings.HasSuffix(wd, "/cmd/web_server") {
		return filepath.Dir(filepath.Dir(wd))
	}
	return wd
}

func resolvePipelinePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	root := pipelineProjectRoot()
	candidates := []string{
		filepath.Join(root, p),
		filepath.Join(root, "input", p),
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return filepath.Clean(c)
		}
	}
	return filepath.Clean(candidates[0])
}

func pipelineStageLabel(stage string) string {
	switch stage {
	case pipeline.StagePrepare:
		return "S1 准备章节"
	case pipeline.StageStoryboard:
		return "S2 分镜与绘图提示词"
	case pipeline.StageTTS:
		return "S3 IndexTTS 配音"
	case pipeline.StageImages:
		return "S4 Ming-Image 生图"
	case pipeline.StageSubtitles:
		return "S5 字幕与时间轴"
	case pipeline.StageDatabase:
		return "S6 记录数据库"
	case pipeline.StageJianying:
		return "S7 剪映草稿"
	}
	return stage
}

// apiPipelineChapters 列出 input 目录下可处理的章节
func apiPipelineChapters(c *gin.Context) {
	root := pipelineProjectRoot()
	inputDir := filepath.Join(root, "input")
	type chapterItem struct {
		Path  string `json:"path"`
		Novel string `json:"novel"`
		Name  string `json:"name"`
		Label string `json:"label"`
	}
	items := make([]chapterItem, 0)
	novels, _ := os.ReadDir(inputDir)
	for _, n := range novels {
		if !n.IsDir() {
			continue
		}
		novelDir := filepath.Join(inputDir, n.Name())
		entries, _ := os.ReadDir(novelDir)
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			dir := filepath.Join(novelDir, e.Name())
			hasTxt := false
			files, _ := os.ReadDir(dir)
			for _, f := range files {
				if !f.IsDir() && strings.HasSuffix(strings.ToLower(f.Name()), ".txt") {
					hasTxt = true
					break
				}
			}
			if !hasTxt {
				continue
			}
			rel, _ := filepath.Rel(root, dir)
			items = append(items, chapterItem{
				Path:  filepath.ToSlash(rel),
				Novel: n.Name(),
				Name:  e.Name(),
				Label: n.Name() + " / " + e.Name(),
			})
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Label < items[j].Label })
	c.JSON(http.StatusOK, gin.H{"chapters": items})
}

// apiPipelineRun 启动一次新流水线任务（异步执行，进度通过 WebSocket + /api/pipeline/status 获取）
func apiPipelineRun(c *gin.Context) {
	var req struct {
		ChapterPath string `json:"chapter_path"`
		OutputDir   string `json:"output_dir"`
		Title       string `json:"title"`
		Style       string `json:"style"`
		Shots       int    `json:"shots"`
		Size        string `json:"size"`
		Voice       string `json:"voice"`
		From        string `json:"from_stage"`
		To          string `json:"to_stage"`
		Force       bool   `json:"force"`
		SkipDB      bool   `json:"skip_database"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "参数解析失败: " + err.Error()})
		return
	}
	if strings.TrimSpace(req.ChapterPath) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少 chapter_path"})
		return
	}
	chapterPath := resolvePipelinePath(req.ChapterPath)
	if _, err := os.Stat(chapterPath); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "章节路径不存在: " + chapterPath})
		return
	}
	outDir := ""
	if strings.TrimSpace(req.OutputDir) != "" {
		raw := strings.TrimSpace(req.OutputDir)
		if filepath.IsAbs(raw) {
			outDir = filepath.Clean(raw)
		} else {
			slash := filepath.ToSlash(raw)
			if slash == "output" || strings.HasPrefix(slash, "output/") {
				outDir = filepath.Join(pipelineProjectRoot(), filepath.FromSlash(slash))
			} else {
				// 相对路径默认相对 output 目录，例如 "幽灵客栈/chapter_02"
				outDir = filepath.Join(pipelineProjectRoot(), "output", filepath.FromSlash(slash))
			}
		}
	}
	if req.Size == "" {
		req.Size = "draft"
	}

	// 同一时间只允许一个流水线任务（本机 GPU 同时只适合跑一条生图/配音流水线）
	pipelineJobsMu.Lock()
	for _, j := range pipelineJobs {
		if j.Status == "running" {
			pipelineJobsMu.Unlock()
			c.JSON(http.StatusConflict, gin.H{"error": "已有流水线任务正在运行，请等待完成后再启动", "job": j})
			return
		}
	}
	pipelineJobSeq++
	jobID := fmt.Sprintf("pipe_%d_%d", time.Now().Unix(), pipelineJobSeq)
	job := &pipelineJob{
		ID:          jobID,
		ChapterPath: chapterPath,
		OutputDir:   outDir,
		Status:      "running",
		StartedAt:   time.Now().Format(time.RFC3339),
		Logs:        make([]pipelineLogLine, 0, 64),
	}
	pipelineJobs[jobID] = job
	pipelineJobsMu.Unlock()

	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				pipelineJobsMu.Lock()
				job.Status = "failed"
				job.Error = fmt.Sprintf("panic: %v", rec)
				job.FinishedAt = time.Now().Format(time.RFC3339)
				pipelineJobsMu.Unlock()
			}
		}()
		cfg, err := config.Load("")
		if err != nil {
			cfg = config.Default()
		}
		logger := zap.NewNop()
		runner := pipeline.NewRunner(cfg, logger)
		bc := broadcast.GlobalBroadcastService
		runner.OnEvent = func(ev pipeline.Event) {
			line := pipelineLogLine{
				Time:    time.Now().Format("15:04:05"),
				Stage:   ev.Stage,
				Status:  ev.Status,
				Message: ev.Message,
			}
			if ev.ShotID > 0 {
				line.Message = fmt.Sprintf("[镜头 %d] %s", ev.ShotID, ev.Message)
			}
			pipelineJobsMu.Lock()
			job.Logs = append(job.Logs, line)
			if len(job.Logs) > 300 {
				job.Logs = job.Logs[len(job.Logs)-300:]
			}
			pipelineJobsMu.Unlock()

			if bc != nil {
				msgType := "message"
				switch ev.Status {
				case "done":
					msgType = "success"
				case "failed":
					msgType = "error"
				}
				prefix := "pipeline:" + pipelineStageLabel(ev.Stage)
				if ev.ShotID > 0 {
					prefix += fmt.Sprintf("[镜头%d]", ev.ShotID)
				}
				if ev.Status == "start" {
					bc.SendLog(prefix, "▶ "+ev.Message, broadcast.GetTimeStr())
				} else if ev.Status == "done" || ev.Status == "skip" {
					bc.SendLog(prefix, "✔ "+ev.Message, broadcast.GetTimeStr())
				} else if ev.Status == "failed" {
					bc.SendLog(prefix, "✘ "+ev.Message, broadcast.GetTimeStr())
				} else {
					bc.SendMessage(prefix, ev.Message, broadcast.GetTimeStr())
				}
				_ = msgType
			}
		}

		start := time.Now()
		res, runErr := runner.Run(context.Background(), pipeline.RunOptions{
			ChapterPath:  chapterPath,
			OutputDir:    outDir,
			Title:        req.Title,
			Style:        req.Style,
			Shots:        req.Shots,
			Size:         req.Size,
			Voice:        req.Voice,
			From:         req.From,
			To:           req.To,
			Force:        req.Force,
			SkipDatabase: req.SkipDB,
		})
		pipelineJobsMu.Lock()
		defer pipelineJobsMu.Unlock()
		job.ElapsedMs = time.Since(start).Milliseconds()
		job.FinishedAt = time.Now().Format(time.RFC3339)
		if res != nil {
			job.OutputDir = res.OutputDir
			job.Chapter = res.Chapter
			job.StagesRun = res.StagesRun
			job.Result = res
		}
		if runErr != nil {
			job.Status = "failed"
			job.Error = runErr.Error()
		} else {
			job.Status = "done"
		}
		if bc != nil {
			if runErr != nil {
				bc.SendLog("pipeline", "✘ 流水线失败: "+runErr.Error(), broadcast.GetTimeStr())
			} else {
				bc.SendLog("pipeline", "✔ 流水线全部完成: "+job.OutputDir, broadcast.GetTimeStr())
			}
		}
	}()

	c.JSON(http.StatusOK, gin.H{"status": "started", "job": job})
}

// apiPipelineStatus 查询任务与 manifest 状态
func apiPipelineStatus(c *gin.Context) {
	rawOutDir := c.Query("out_dir")
	outDir := resolvePipelinePath(rawOutDir)
	jobID := c.Query("job_id")

	var job *pipelineJob
	pipelineJobsMu.Lock()
	if jobID != "" {
		if j, ok := pipelineJobs[jobID]; ok {
			copyJob := *j
			copyJob.Logs = append([]pipelineLogLine(nil), j.Logs...)
			job = &copyJob
		}
	}
	if job == nil && outDir != "" {
		// 找最近一个该输出目录的任务（也覆盖服务重启后 job_id 失效的情况）
		var latest *pipelineJob
		for _, j := range pipelineJobs {
			if j.OutputDir == outDir {
				if latest == nil || j.StartedAt > latest.StartedAt {
					latest = j
				}
			}
		}
		if latest != nil {
			copyJob := *latest
			copyJob.Logs = append([]pipelineLogLine(nil), latest.Logs...)
			job = &copyJob
		}
	}
	pipelineJobsMu.Unlock()

	if outDir == "" && job != nil {
		outDir = job.OutputDir
	}
	resp := gin.H{"job": job, "stages": pipeline.StageOrder}
	if outDir != "" {
		manifestPath := filepath.Join(outDir, "manifest.json")
		if data, err := os.ReadFile(manifestPath); err == nil {
			var m map[string]interface{}
			if json.Unmarshal(data, &m) == nil {
				resp["manifest"] = m
			}
		}
		if sbData, err := os.ReadFile(filepath.Join(outDir, "storyboard.json")); err == nil {
			var sb map[string]interface{}
			if json.Unmarshal(sbData, &sb) == nil {
				resp["storyboard"] = sb
			}
		}
		resp["output_dir"] = outDir
	}
	c.JSON(http.StatusOK, resp)
}

// apiPipelineJobs 列出所有任务
func apiPipelineJobs(c *gin.Context) {
	pipelineJobsMu.Lock()
	list := make([]*pipelineJob, 0, len(pipelineJobs))
	for _, j := range pipelineJobs {
		copyJob := *j
		copyJob.Logs = nil
		list = append(list, &copyJob)
	}
	pipelineJobsMu.Unlock()
	sort.Slice(list, func(i, j int) bool { return list[i].StartedAt > list[j].StartedAt })
	c.JSON(http.StatusOK, gin.H{"jobs": list})
}

// ---------------------------------------------------------------------------
// 服务健康检查 / 配置查看 / 成片记录 / 剪映草稿重装
// ---------------------------------------------------------------------------

type pipelineServiceStatus struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	OK        bool   `json:"ok"`
	Detail    string `json:"detail"`
	LatencyMs int64  `json:"latency_ms"`
	Hint      string `json:"hint,omitempty"`
}

// apiPipelineHealth 并发检查新工作流依赖的服务是否可用
func apiPipelineHealth(c *gin.Context) {
	cfg, err := config.Load("")
	if err != nil {
		cfg = config.Default()
	}
	logger := zap.NewNop()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	checks := []struct {
		id, name, hint string
		fn             func() error
	}{
		{
			id: "lmstudio", name: "LM Studio（分镜/提示词）",
			hint: "打开 LM Studio，加载模型并开启本地服务（默认 1234 端口）；把 services.lmstudio.model 设为 /v1/models 返回的模型 id",
			fn:   func() error { return lmstudio.NewClient(cfg.Services.LMStudio, logger).Health(ctx) },
		},
		{
			id: "mingimage", name: "Ming-Image sd-server（生图）",
			hint: "在项目根目录运行 ./scripts/sdserver/start-sdserver.sh（默认 127.0.0.1:1235）；首次使用先运行 ./scripts/sdserver/download-models.sh 并准备 ./bin/sd-server，详见 README「安装依赖服务」",
			fn:   func() error { return mingimage.NewClient(cfg.Services.MingImage, logger).Health(ctx) },
		},
		{
			id: "indextts", name: "IndexTTS 2.5（配音）",
			hint: "检查 config.yaml / config.local.yaml 的 services.indextts.project_dir（默认 ~/index-tts，需含 indextts/ 与 checkpoints/ 权重）；批量脚本 scripts/index_tts/batch_synth_v25.py 随仓库自带；可运行 ./scripts/check-env.sh 自检",
			fn:   func() error { return indextts2.NewCLIRunner(cfg.Services.IndexTTS, logger).Health(ctx) },
		},
	}

	results := make([]pipelineServiceStatus, len(checks))
	var wg sync.WaitGroup
	for i, ck := range checks {
		wg.Add(1)
		go func(idx int, id, name, hint string, fn func() error) {
			defer wg.Done()
			start := time.Now()
			runErr := fn()
			st := pipelineServiceStatus{
				ID:        id,
				Name:      name,
				OK:        runErr == nil,
				LatencyMs: time.Since(start).Milliseconds(),
				Hint:      hint,
			}
			if runErr != nil {
				st.Detail = runErr.Error()
			} else {
				st.Detail = "可用"
			}
			results[idx] = st
		}(i, ck.id, ck.name, ck.hint, ck.fn)
	}
	wg.Wait()

	refAudio := cfg.Pipeline.ReferenceAudio
	refOK := false
	if refAudio != "" {
		abs := refAudio
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(pipelineProjectRoot(), refAudio)
		}
		if _, err := os.Stat(abs); err == nil {
			refOK = true
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"services":           results,
		"reference_audio":    gin.H{"ok": refOK, "path": refAudio},
		"checked_at":         time.Now().Format("15:04:05"),
		"all_required_ready": results[0].OK && results[1].OK && results[2].OK,
	})
}

// apiPipelineConfig 返回当前生效的新工作流配置（只读，便于前端「设置」页展示）
func apiPipelineConfig(c *gin.Context) {
	cfg, err := config.Load("")
	loadErr := ""
	if err != nil {
		cfg = config.Default()
		loadErr = err.Error()
	}
	cfgFile, _ := config.FindConfigFile("")
	dbPath := viper.GetString("database.path")
	if dbPath == "" {
		dbPath = "./db.sqlite"
	}
	c.JSON(http.StatusOK, gin.H{
		"config_file": cfgFile,
		"load_error":  loadErr,
		"database":    gin.H{"path": dbPath},
		"services": gin.H{
			"lmstudio": gin.H{
				"base_url":        cfg.Services.LMStudio.BaseURL,
				"model":           cfg.Services.LMStudio.Model,
				"temperature":     cfg.Services.LMStudio.Temperature,
				"max_tokens":      cfg.Services.LMStudio.MaxTokens,
				"timeout_seconds": cfg.Services.LMStudio.TimeoutSeconds,
			},
			"mingimage": gin.H{
				"base_url":        cfg.Services.MingImage.BaseURL,
				"mode":            cfg.Services.MingImage.Mode,
				"draft_size":      cfg.Services.MingImage.DraftSize,
				"final_size":      cfg.Services.MingImage.FinalSize,
				"steps":           cfg.Services.MingImage.Steps,
				"flow_shift":      cfg.Services.MingImage.FlowShift,
				"cfg_scale":       cfg.Services.MingImage.CFGScale,
				"sampler":         cfg.Services.MingImage.Sampler,
				"scheduler":       cfg.Services.MingImage.Scheduler,
				"prompt_suffix":   cfg.Services.MingImage.PromptSuffix,
				"timeout_seconds": cfg.Services.MingImage.TimeoutSeconds,
			},
			"indextts": gin.H{
				"project_dir":     cfg.Services.IndexTTS.ProjectDir,
				"script_path":     cfg.Services.IndexTTS.ScriptPath,
				"uv_bin":          cfg.Services.IndexTTS.UvBin,
				"model_dir":       cfg.Services.IndexTTS.ModelDir,
				"lang":            cfg.Services.IndexTTS.Lang,
				"timeout_seconds": cfg.Services.IndexTTS.TimeoutSeconds,
			},
		},
		"pipeline": gin.H{
			"output_dir":                  cfg.Pipeline.OutputDir,
			"reference_audio":             cfg.Pipeline.ReferenceAudio,
			"images_per_100_chars":        cfg.Pipeline.ImagesPer100Chars,
			"min_shots":                   cfg.Pipeline.MinShots,
			"max_shots":                   cfg.Pipeline.MaxShots,
			"max_chars_per_chunk":         cfg.Pipeline.MaxCharsPerChunk,
			"silence_ms":                  cfg.Pipeline.SilenceMs,
			"seed_base":                   cfg.Pipeline.SeedBase,
			"max_subtitle_chars_per_line": cfg.Pipeline.MaxSubtitleCharsPerLine,
			"style_hint":                  cfg.Pipeline.StyleHint,
		},
	})
}

// apiPipelineRecords 返回数据库中的成片记录（项目 → 章节 → 场景），供「成片记录」页展示
func apiPipelineRecords(c *gin.Context) {
	projects, err := database.GetAllProjects()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取成片记录失败: " + err.Error()})
		return
	}
	root := pipelineProjectRoot()
	outRoot := filepath.Join(root, "output")

	toAssetURL := func(p string) string {
		if strings.TrimSpace(p) == "" {
			return ""
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			return ""
		}
		rel, err := filepath.Rel(outRoot, abs)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			return ""
		}
		parts := strings.Split(filepath.ToSlash(rel), "/")
		for i, seg := range parts {
			parts[i] = url.PathEscape(seg)
		}
		return "/files/output/" + strings.Join(parts, "/")
	}

	type recordScene struct {
		ID          uint    `json:"id"`
		Index       int     `json:"index"`
		Title       string  `json:"title"`
		Narration   string  `json:"narration"`
		ImagePrompt string  `json:"image_prompt"`
		FinalPrompt string  `json:"final_prompt"`
		ImageURL    string  `json:"image_url"`
		AudioURL    string  `json:"audio_url"`
		Status      string  `json:"status"`
		DurationSec float64 `json:"duration_sec"`
		Size        string  `json:"size"`
		Seed        int     `json:"seed"`
	}
	type recordChapter struct {
		ID         uint          `json:"id"`
		ProjectID  uint          `json:"project_id"`
		Title      string        `json:"title"`
		CharCount  int           `json:"char_count"`
		UpdatedAt  string        `json:"updated_at"`
		SceneCount int           `json:"scene_count"`
		Completed  int           `json:"completed"`
		OutDir     string        `json:"out_dir"`
		Scenes     []recordScene `json:"scenes"`
	}
	type recordProject struct {
		ID       uint            `json:"id"`
		Name     string          `json:"name"`
		Chapters []recordChapter `json:"chapters"`
	}

	out := make([]recordProject, 0, len(projects))
	for _, p := range projects {
		rp := recordProject{ID: p.ID, Name: p.Name, Chapters: make([]recordChapter, 0, len(p.Chapters))}
		chapters := append([]database.Chapter(nil), p.Chapters...)
		sort.Slice(chapters, func(i, j int) bool { return chapters[i].ID < chapters[j].ID })
		for _, ch := range chapters {
			rc := recordChapter{
				ID:         ch.ID,
				ProjectID:  ch.ProjectID,
				Title:      ch.Title,
				CharCount:  len([]rune(ch.Content)),
				UpdatedAt:  ch.UpdatedAt.Format("2006-01-02 15:04"),
				SceneCount: len(ch.Scenes),
				Scenes:     make([]recordScene, 0, len(ch.Scenes)),
			}
			scenes := append([]database.Scene(nil), ch.Scenes...)
			sort.Slice(scenes, func(i, j int) bool {
				if scenes[i].Sort == scenes[j].Sort {
					return scenes[i].ID < scenes[j].ID
				}
				return scenes[i].Sort < scenes[j].Sort
			})
			for _, sc := range scenes {
				// 由场景图片路径反推章节输出目录（相对项目根，例如 output/幽灵客栈/chapter_02）
				if rc.OutDir == "" && sc.ImageURL != "" {
					if abs, err := filepath.Abs(sc.ImageURL); err == nil {
						dir := filepath.Dir(filepath.Dir(abs))
						if rel, err := filepath.Rel(root, dir); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
							rc.OutDir = filepath.ToSlash(rel)
						}
					}
				}
				rs := recordScene{
					ID:          sc.ID,
					Index:       sc.Sort,
					Title:       sc.Title,
					Narration:   sc.Description,
					ImagePrompt: sc.PromptResponse,
					FinalPrompt: sc.Prompt,
					ImageURL:    toAssetURL(sc.ImageURL),
					AudioURL:    toAssetURL(sc.AudioURL),
					Status:      sc.Status,
				}
				if sc.WorkflowDetails != "" {
					var details struct {
						Timing struct {
							DurationSec float64 `json:"duration_sec"`
						} `json:"timing"`
						ImageState struct {
							Size string `json:"size"`
							Seed int    `json:"seed"`
						} `json:"image_state"`
					}
					if json.Unmarshal([]byte(sc.WorkflowDetails), &details) == nil {
						rs.DurationSec = details.Timing.DurationSec
						rs.Size = details.ImageState.Size
						rs.Seed = details.ImageState.Seed
					}
				}
				if sc.Status == "completed" {
					rc.Completed++
				}
				rc.Scenes = append(rc.Scenes, rs)
			}
			rp.Chapters = append(rp.Chapters, rc)
		}
		out = append(out, rp)
	}
	c.JSON(http.StatusOK, gin.H{"projects": out})
}

// apiPipelineJianying 根据已有 timeline.json 重新导出并安装剪映草稿（不重跑生图/配音）。
// 典型用途：之前安装时剪映开着导致草稿被覆盖，关闭剪映后点一下即可重新导入。
func apiPipelineJianying(c *gin.Context) {
	var req struct {
		OutDir string `json:"out_dir"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.OutDir) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少 out_dir"})
		return
	}
	outDir := resolvePipelinePath(req.OutDir)
	if _, err := os.Stat(filepath.Join(outDir, "timeline.json")); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "该目录还没有 timeline.json，请先完成 S5 字幕阶段"})
		return
	}

	// 项目名：优先沿用已有 jianying/ 下的草稿目录名，否则按 <小说>_<章节标题> 推导
	projectName := ""
	if entries, err := os.ReadDir(filepath.Join(outDir, "jianying")); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				projectName = e.Name()
				break
			}
		}
	}
	if projectName == "" {
		novel := ""
		if data, err := os.ReadFile(filepath.Join(outDir, "chapter.json")); err == nil {
			var meta struct {
				Novel string `json:"novel"`
			}
			if json.Unmarshal(data, &meta) == nil {
				novel = meta.Novel
			}
		}
		if novel == "" {
			novel = filepath.Base(filepath.Dir(outDir))
		}
		title := filepath.Base(outDir)
		if data, err := os.ReadFile(filepath.Join(outDir, "content.txt")); err == nil {
			for _, line := range strings.Split(string(data), "\n") {
				line = strings.TrimSpace(line)
				if line != "" {
					title = line
					break
				}
			}
		}
		projectName = strings.TrimSpace(novel + "_" + title)
	}

	srtPath := ""
	if entries, err := os.ReadDir(outDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".srt") {
				srtPath = filepath.Join(outDir, e.Name())
				break
			}
		}
	}

	res, err := capcut.ExportTimelineProject(capcut.TimelineExportOptions{
		ChapterDir:  outDir,
		ProjectName: projectName,
		SRTFile:     srtPath,
		Install:     true,
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "result": res})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success", "result": res})
}
