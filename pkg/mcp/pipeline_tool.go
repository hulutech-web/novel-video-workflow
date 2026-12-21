package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	mcp "github.com/mark3labs/mcp-go/mcp"
	"go.uber.org/zap"

	"novel-video-workflow/pkg/broadcast"
	"novel-video-workflow/pkg/config"
	"novel-video-workflow/pkg/pipeline"
)

// registerPipelineTool 注册新工作流工具 run_chapter_pipeline
func (h *Handler) registerPipelineTool() {
	tool := mcp.NewTool("run_chapter_pipeline",
		mcp.WithDescription("Run the new shot-based pipeline for a chapter: LM Studio storyboard prompts -> IndexTTS 2.5 batch voice -> Ming-Image sd-server images -> SRT subtitles -> SQLite record -> JianYing draft export. Resumable: completed stages/shots are skipped unless force=true."),
		mcp.WithString("chapter_path", mcp.Required(), mcp.Description("Path to the chapter txt file or a directory containing the txt")),
		mcp.WithString("output_dir", mcp.Description("Output directory (default: output/<novel>/<chapter>)")),
		mcp.WithString("title", mcp.Description("Chapter title")),
		mcp.WithString("style", mcp.Description("Style hint overriding pipeline.style_hint")),
		mcp.WithNumber("shots", mcp.Description("Manually specify number of shots")),
		mcp.WithString("size", mcp.Description("Image size: draft | final | WxH"), mcp.DefaultString("draft")),
		mcp.WithString("voice", mcp.Description("Reference audio path overriding pipeline.reference_audio")),
		mcp.WithString("from_stage", mcp.Description("Start stage: S1 | S2 | S3 | S4 | S5 | S6 | S7")),
		mcp.WithString("to_stage", mcp.Description("End stage: S1 | S2 | S3 | S4 | S5 | S6 | S7")),
		mcp.WithBoolean("force", mcp.Description("Ignore completed state and redo"), mcp.DefaultBool(false)),
		mcp.WithBoolean("skip_database", mcp.Description("Skip S6 SQLite recording"), mcp.DefaultBool(false)),
	)
	h.server.AddTool(tool, h.handleRunChapterPipeline)
	h.toolNames = append(h.toolNames, "run_chapter_pipeline")
}

func (h *Handler) handleRunChapterPipeline(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	chapterPath, err := request.RequireString("chapter_path")
	if err != nil {
		return mcp.NewToolResultError("Missing required parameter: chapter_path"), nil
	}

	cfg, err := config.Load("")
	if err != nil {
		h.logger.Error("加载配置失败", zap.Error(err))
		return mcp.NewToolResultError(fmt.Sprintf("加载配置失败: %v", err)), nil
	}

	runner := pipeline.NewRunner(cfg, h.logger)
	bc := broadcast.GlobalBroadcastService
	if bc == nil {
		bc = broadcast.NewBroadcastService()
	}
	runner.OnEvent = func(ev pipeline.Event) {
		msg := ev.Message
		if ev.ShotID > 0 {
			msg = fmt.Sprintf("[镜头 %d] %s", ev.ShotID, ev.Message)
		}
		bc.SendMessage("pipeline:"+ev.Stage, msg, broadcast.GetTimeStr())
	}

	opts := pipeline.RunOptions{
		ChapterPath:  chapterPath,
		OutputDir:    request.GetString("output_dir", ""),
		Title:        request.GetString("title", ""),
		Style:        request.GetString("style", ""),
		Shots:        int(request.GetInt("shots", 0)),
		Size:         request.GetString("size", "draft"),
		Voice:        request.GetString("voice", ""),
		From:         request.GetString("from_stage", ""),
		To:           request.GetString("to_stage", ""),
		Force:        request.GetBool("force", false),
		SkipDatabase: request.GetBool("skip_database", false),
	}

	start := time.Now()
	res, runErr := runner.Run(ctx, opts)
	payload := map[string]any{
		"success":                runErr == nil,
		"elapsed_ms":             time.Since(start).Milliseconds(),
		"chapter":                res.Chapter,
		"output_dir":             res.OutputDir,
		"stages_run":             res.StagesRun,
		"storyboard":             res.Storyboard,
		"timeline":               res.Timeline,
		"srt_file":               res.SRTFile,
		"jianying_project_dir":   res.JianyingProjectDir,
		"jianying_installed_dir": res.JianyingInstalledDir,
		"db_project_id":          res.DBProjectID,
		"db_chapter_id":          res.DBChapterID,
		"db_scene_count":         res.DBSceneCount,
		"manifest":               res.Manifest,
	}
	if runErr != nil {
		payload["error"] = runErr.Error()
	}
	data, _ := json.MarshalIndent(payload, "", "  ")
	if runErr != nil {
		return mcp.NewToolResultError(string(data)), nil
	}
	return mcp.NewToolResultText(string(data)), nil
}
