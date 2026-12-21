// 新工作流命令行入口：以镜头（Shot）为核心，串联 LM Studio 分镜、IndexTTS 2.5 配音、
// Ming-Image (sd-server) 生图与字幕时间轴。
//
// 用法示例：
//
//	go run ./cmd/pipeline -chapter input/幽灵客栈/chapter_02 -size draft
//	go run ./cmd/pipeline -chapter input/幽灵客栈/chapter_02 -from S4 -to S5      # 只补生图与字幕
//	go run ./cmd/pipeline -chapter input/幽灵客栈/chapter_02 -force              # 全部重做
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"go.uber.org/zap"

	"novel-video-workflow/pkg/config"
	"novel-video-workflow/pkg/pipeline"
)

func main() {
	var (
		configPath  = flag.String("config", "", "config.yaml 路径（默认自动查找）")
		chapterPath = flag.String("chapter", "", "章节 txt 文件或包含 txt 的目录（必填）")
		outputDir   = flag.String("out", "", "输出目录（默认 output/<小说>/<章节>）")
		title       = flag.String("title", "", "章节标题（默认取章节名）")
		style       = flag.String("style", "", "风格提示词（覆盖 pipeline.style_hint）")
		shots       = flag.Int("shots", 0, "手动指定镜头数（默认按字数自动计算）")
		size        = flag.String("size", "draft", "图片尺寸：draft | final | WxH")
		voice       = flag.String("voice", "", "参考音频路径（覆盖 pipeline.reference_audio）")
		from        = flag.String("from", "", "起始阶段 S1..S7")
		to          = flag.String("to", "", "结束阶段 S1..S7")
		force       = flag.Bool("force", false, "忽略已完成状态，强制重做")
		noDB        = flag.Bool("no-db", false, "跳过 S6 数据库记录")
	)
	flag.Parse()

	if *chapterPath == "" {
		flag.Usage()
		fmt.Fprintln(os.Stderr, "\n错误: 必须指定 -chapter")
		os.Exit(2)
	}

	logger, _ := zap.NewDevelopment()
	defer logger.Sync()

	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "加载配置失败: %v\n", err)
		os.Exit(1)
	}

	runner := pipeline.NewRunner(cfg, logger)
	runner.OnEvent = func(ev pipeline.Event) {
		ts := time.Now().Format("15:04:05")
		prefix := ev.Stage
		if ev.ShotID > 0 {
			prefix = fmt.Sprintf("%s[shot %d]", ev.Stage, ev.ShotID)
		}
		switch ev.Status {
		case "start":
			fmt.Printf("[%s] ▶ %s %s\n", ts, prefix, ev.Message)
		case "done":
			fmt.Printf("[%s] ✔ %s 完成: %s\n", ts, prefix, ev.Message)
		case "skip":
			fmt.Printf("[%s] ↷ %s 跳过: %s\n", ts, prefix, ev.Message)
		case "failed":
			fmt.Printf("[%s] ✘ %s 失败: %s\n", ts, prefix, ev.Message)
		default:
			if ev.Message != "" {
				fmt.Printf("[%s]   %s %s\n", ts, prefix, ev.Message)
			}
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	start := time.Now()
	res, err := runner.Run(ctx, pipeline.RunOptions{
		ChapterPath:  *chapterPath,
		OutputDir:    *outputDir,
		Title:        *title,
		Style:        *style,
		Shots:        *shots,
		Size:         *size,
		Voice:        *voice,
		From:         *from,
		To:           *to,
		Force:        *force,
		SkipDatabase: *noDB,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "\n流水线失败: %v\n", err)
		if res != nil {
			printSummary(res)
		}
		os.Exit(1)
	}
	fmt.Printf("\n流水线完成，用时 %s\n", time.Since(start).Round(time.Second))
	printSummary(res)
}

func printSummary(res *pipeline.RunResult) {
	fmt.Printf("章节: %s\n输出目录: %s\n", res.Chapter, res.OutputDir)
	fmt.Printf("执行阶段: %v\n", res.StagesRun)
	if res.Storyboard != nil {
		fmt.Printf("镜头数: %d\n", len(res.Storyboard.Shots))
		for _, s := range res.Storyboard.Shots {
			fmt.Printf("  #%02d [%s] %s\n", s.ID, s.Emotion, truncate(s.Narration, 40))
		}
	}
	if res.SRTFile != "" {
		fmt.Printf("字幕: %s\n", res.SRTFile)
	}
	if res.TimelineFile != "" {
		fmt.Printf("时间轴: %s\n", res.TimelineFile)
	}
	if res.JianyingProjectDir != "" {
		fmt.Printf("剪映草稿: %s\n", res.JianyingProjectDir)
	}
	if res.JianyingInstalledDir != "" {
		fmt.Printf("已安装到剪映: %s\n", res.JianyingInstalledDir)
	}
	if res.DBChapterID > 0 {
		fmt.Printf("数据库记录: project_id=%d chapter_id=%d scenes=%d\n", res.DBProjectID, res.DBChapterID, res.DBSceneCount)
	}
	if res.OutputDir != "" {
		fmt.Printf("清单: %s\n", filepath.Join(res.OutputDir, "manifest.json"))
	}
	if res.Manifest != nil {
		if data, err := json.MarshalIndent(res.Manifest.Stages, "", "  "); err == nil {
			fmt.Printf("阶段状态:\n%s\n", string(data))
		}
	}
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
