package pipeline

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"go.uber.org/zap"

	"novel-video-workflow/pkg/capcut"
)

// runJianying S7：按 timeline.json 生成剪映草稿，并尝试安装到本机剪映草稿目录
func (r *Runner) runJianying(info *chapterInfo, outDir string, m *Manifest, result *RunResult) error {
	start := time.Now()
	st := m.Stage(StageJianying)
	st.Status = StatusRunning
	st.StartedAt = start.Format(time.RFC3339)
	st.Error = ""
	r.emit(Event{Stage: StageJianying, Status: "start", Message: "生成剪映草稿"})

	// 项目名：<小说>_<章节标题>，避免不同小说同名冲突
	title := chapterTitleFromContent(info.Content, info.Chapter)
	projectName := title
	if info.Novel != "" {
		projectName = strings.TrimSpace(info.Novel + "_" + title)
	}

	srtPath := filepath.Join(outDir, info.Chapter+".srt")
	if !FileExists(srtPath) {
		srtPath = ""
	}

	res, err := capcut.ExportTimelineProject(capcut.TimelineExportOptions{
		ChapterDir:  outDir,
		ProjectName: projectName,
		SRTFile:     srtPath,
		Install:     true,
	})
	if err != nil && (res == nil || res.ProjectDir == "") {
		st.Status = StatusFailed
		st.Error = err.Error()
		r.emit(Event{Stage: StageJianying, Status: "failed", Message: err.Error()})
		return fmt.Errorf("导出剪映草稿失败: %w", err)
	}

	msg := fmt.Sprintf("草稿 %d 个镜头，时长 %.1fs", res.Shots, float64(res.DurationMs)/1000.0)
	if err != nil {
		// 便携草稿已生成，只是未安装到剪映
		r.logger.Warn("剪映草稿已生成但未能安装到剪映草稿目录", zap.Error(err))
		msg += "（未自动安装到剪映：" + err.Error() + "）"
	} else if res.InstalledDir != "" {
		msg += "，已安装到剪映：" + res.InstalledDir
	}
	result.JianyingProjectDir = res.ProjectDir
	result.JianyingInstalledDir = res.InstalledDir

	st.Status = StatusDone
	st.FinishedAt = time.Now().Format(time.RFC3339)
	st.DurationMs = time.Since(start).Milliseconds()
	st.Artifacts = []string{res.ProjectDir}
	st.Message = msg
	r.logger.Info("S7 剪映草稿完成",
		zap.String("project_dir", res.ProjectDir),
		zap.String("installed_dir", res.InstalledDir))
	r.emit(Event{Stage: StageJianying, Status: "done", Message: msg})
	return nil
}
