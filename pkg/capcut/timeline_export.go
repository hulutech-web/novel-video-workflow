package capcut

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"novel-video-workflow/pkg/capcut/internal/material"
	"novel-video-workflow/pkg/capcut/internal/script"
	"novel-video-workflow/pkg/capcut/internal/segment"
	"novel-video-workflow/pkg/capcut/internal/srt"
	"novel-video-workflow/pkg/capcut/internal/track"
	"novel-video-workflow/pkg/capcut/internal/types"

	"github.com/google/uuid"
)

// TimelineShot 对应新流水线 timeline.json 里的单个镜头
type TimelineShot struct {
	ShotID  int    `json:"shot_id"`
	Text    string `json:"text"`
	Audio   string `json:"audio"`
	Image   string `json:"image"`
	StartMs int64  `json:"start_ms"`
	EndMs   int64  `json:"end_ms"`
}

// Timeline 对应新流水线生成的 timeline.json
type Timeline struct {
	TotalMs  int64          `json:"total_ms"`
	TotalSec float64        `json:"total_sec"`
	Shots    []TimelineShot `json:"shots"`
}

// TimelineExportOptions 新流水线导出剪映草稿的参数
type TimelineExportOptions struct {
	ChapterDir  string // 流水线输出目录（包含 timeline.json / audio / images / .srt）
	ProjectName string // 剪映项目名（默认取目录名）
	SRTFile     string // 字幕文件（默认查找 <章节名>.srt 或唯一 srt）
	Install     bool   // 是否复制到本机剪映草稿目录并更新 root_meta_info.json
	DraftRoot   string // 覆盖剪映草稿根目录（测试用）
	FPS         int    // 默认 30
}

// TimelineExportResult 导出结果
type TimelineExportResult struct {
	ProjectDir   string `json:"project_dir"`   // 输出目录内的剪映草稿文件夹（可移植备份）
	InstalledDir string `json:"installed_dir"` // 复制到剪映草稿目录后的路径（未安装为空）
	DraftInfo    string `json:"draft_info"`    // draft_info.json 路径
	Shots        int    `json:"shots"`
	DurationMs   int64  `json:"duration_ms"`
}

// ExportTimelineProject 根据新流水线的 timeline.json 生成剪映草稿（每个镜头独立的图片/配音片段，
// 按实测音频时长精确对齐，不依赖 ffprobe）。
func ExportTimelineProject(opts TimelineExportOptions) (*TimelineExportResult, error) {
	if opts.ChapterDir == "" {
		return nil, fmt.Errorf("缺少 ChapterDir")
	}
	chapterDir, err := filepath.Abs(opts.ChapterDir)
	if err != nil {
		return nil, err
	}
	tlPath := filepath.Join(chapterDir, "timeline.json")
	data, err := os.ReadFile(tlPath)
	if err != nil {
		return nil, fmt.Errorf("读取 timeline.json 失败（请先完成 S5 字幕阶段）: %w", err)
	}
	var tl Timeline
	if err := json.Unmarshal(data, &tl); err != nil {
		return nil, fmt.Errorf("解析 timeline.json 失败: %w", err)
	}
	if len(tl.Shots) == 0 {
		return nil, fmt.Errorf("timeline.json 中没有镜头")
	}
	if tl.TotalMs <= 0 {
		tl.TotalMs = tl.Shots[len(tl.Shots)-1].EndMs
	}

	projectName := opts.ProjectName
	if projectName == "" {
		projectName = filepath.Base(chapterDir)
	}
	projectName = sanitizeProjectName(projectName)
	fps := opts.FPS
	if fps <= 0 {
		fps = 30
	}

	// 输出目录内的草稿文件夹（先建好并复制素材，草稿里使用草稿目录内素材的绝对路径）
	outRoot := filepath.Join(chapterDir, "jianying")
	projectDir := filepath.Join(outRoot, projectName)
	if err := os.RemoveAll(projectDir); err != nil {
		return nil, fmt.Errorf("清理旧草稿失败: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(projectDir, "images"), 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(projectDir, "audio"), 0o755); err != nil {
		return nil, err
	}

	type shotMedia struct {
		shot      TimelineShot
		imagePath string
		audioPath string
		startUs   int64
		durUs     int64
	}
	media := make([]shotMedia, 0, len(tl.Shots))
	for _, s := range tl.Shots {
		imgRel := s.Image
		if imgRel == "" {
			imgRel = filepath.ToSlash(filepath.Join("images", fmt.Sprintf("shot_%03d.png", s.ShotID)))
		}
		imgSrc := filepath.Join(chapterDir, filepath.FromSlash(imgRel))
		if _, err := os.Stat(imgSrc); err != nil {
			return nil, fmt.Errorf("镜头 %d 缺少图片: %s（请先完成 S4 生图）", s.ShotID, imgSrc)
		}
		audioSrc := filepath.Join(chapterDir, filepath.FromSlash(s.Audio))
		if _, err := os.Stat(audioSrc); err != nil {
			return nil, fmt.Errorf("镜头 %d 缺少音频: %s（请先完成 S3 配音）", s.ShotID, audioSrc)
		}
		imgDst := filepath.Join(projectDir, "images", filepath.Base(imgSrc))
		audioDst := filepath.Join(projectDir, "audio", filepath.Base(audioSrc))
		if err := copyFile(imgSrc, imgDst); err != nil {
			return nil, fmt.Errorf("复制图片失败 %s: %w", imgSrc, err)
		}
		if err := copyFile(audioSrc, audioDst); err != nil {
			return nil, fmt.Errorf("复制音频失败 %s: %w", audioSrc, err)
		}
		startUs := s.StartMs * 1000
		durUs := (s.EndMs - s.StartMs) * 1000
		if durUs <= 0 {
			return nil, fmt.Errorf("镜头 %d 时间轴无效: %d-%d ms", s.ShotID, s.StartMs, s.EndMs)
		}
		media = append(media, shotMedia{shot: s, imagePath: imgDst, audioPath: audioDst, startUs: startUs, durUs: durUs})
	}

	// 构建草稿
	sf, err := script.NewScriptFile(1080, 1920, fps)
	if err != nil {
		return nil, fmt.Errorf("创建草稿文件失败: %w", err)
	}
	sf.Duration = tl.TotalMs * 1000 // 微秒

	videoTrackName := stringPtr("视频轨道")
	sf.AddTrack(track.TrackTypeVideo, videoTrackName)
	videoTrack, err := sf.GetTrack("video", videoTrackName)
	if err != nil {
		return nil, fmt.Errorf("创建视频轨道失败: %w", err)
	}

	audioTrackName := stringPtr("音频轨道")
	sf.AddTrack(track.TrackTypeAudio, audioTrackName)
	audioTrack, err := sf.GetTrack("audio", audioTrackName)
	if err != nil {
		return nil, fmt.Errorf("创建音频轨道失败: %w", err)
	}

	// 图片片段：从本镜头开始显示到下一镜头开始（最后镜头到总时长），保证画面连续无空档
	for i, m := range media {
		imgPath := m.imagePath
		imgName := filepath.Base(imgPath)
		vm, err := material.NewVideoMaterial(material.MaterialTypePhoto, &imgPath, nil, &imgName, nil, nil, nil, nil, nil)
		if err != nil {
			return nil, fmt.Errorf("创建图片素材失败 %s: %w", imgPath, err)
		}
		sf.AddMaterial(vm)

		startUs := m.startUs
		endUs := tl.TotalMs * 1000
		if i+1 < len(media) {
			endUs = media[i+1].startUs
		}
		if endUs <= startUs {
			endUs = startUs + m.durUs
		}
		tr := types.NewTimerange(startUs, endUs-startUs)
		videoTrack.AddSegment(segment.NewVideoSegment(vm.MaterialID, tr, tr, 1.0, 1.0, nil))

		// 音频片段：按实测 wav 时长放置
		audioPath := m.audioPath
		audioName := filepath.Base(audioPath)
		am, err := material.NewAudioMaterial(&audioPath, nil, &audioName, nil, float64Ptr(float64(m.durUs)/1e6))
		if err != nil {
			return nil, fmt.Errorf("创建音频素材失败 %s: %w", audioPath, err)
		}
		sf.AddMaterial(am)
		aseg := segment.NewAudioSegment(am.MaterialID, types.NewTimerange(m.startUs, m.durUs), nil, 1.0, 1.0)
		if err := audioTrack.AddSegment(aseg); err != nil {
			return nil, fmt.Errorf("添加音频片段失败: %w", err)
		}
	}

	// 字幕
	srtPath := opts.SRTFile
	if srtPath == "" {
		srtPath = findSRTFile(chapterDir)
	}
	if srtPath != "" {
		if err := addSubtitleTrack(sf, srtPath); err != nil {
			return nil, err
		}
		copied := filepath.Join(projectDir, filepath.Base(srtPath))
		_ = copyFile(srtPath, copied)
	}

	// 写出 draft_info.json
	draftInfoPath := filepath.Join(projectDir, "draft_info.json")
	if err := sf.Dump(draftInfoPath); err != nil {
		return nil, fmt.Errorf("保存 draft_info.json 失败: %w", err)
	}
	allMediaPaths := make([]string, 0, len(media)*2)
	for _, m := range media {
		allMediaPaths = append(allMediaPaths, m.imagePath, m.audioPath)
	}
	if err := writeDraftAuxFiles(projectDir, draftInfoPath, allMediaPaths); err != nil {
		return nil, err
	}

	res := &TimelineExportResult{
		ProjectDir: projectDir,
		DraftInfo:  draftInfoPath,
		Shots:      len(media),
		DurationMs: tl.TotalMs,
	}

	if opts.Install {
		installed, err := installDraftToJianying(projectDir, projectName, opts.DraftRoot, media[0].imagePath, tl.TotalMs)
		if err != nil {
			return res, fmt.Errorf("草稿已生成到 %s，但安装到剪映失败: %w", projectDir, err)
		}
		res.InstalledDir = installed
	}
	return res, nil
}

func sanitizeProjectName(name string) string {
	replacer := strings.NewReplacer("/", "_", "\\", "_", ":", "_", "\x00", "")
	name = strings.TrimSpace(replacer.Replace(name))
	if name == "" {
		return "novel_video_" + time.Now().Format("20060102_150405")
	}
	return name
}

func findSRTFile(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	var found string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".srt") {
			continue
		}
		if found == "" {
			found = filepath.Join(dir, e.Name())
		}
	}
	return found
}

// addSubtitleTrack 把 SRT 字幕加入文本轨道（样式沿用 legacy 剪映生成器）
func addSubtitleTrack(sf *script.ScriptFile, srtPath string) error {
	entries, err := srt.ParseSrtFile(srtPath)
	if err != nil {
		return fmt.Errorf("解析字幕文件失败: %w", err)
	}
	if len(entries) == 0 {
		return nil
	}
	textTrackName := stringPtr("字幕轨道")
	sf.AddTrack(track.TrackTypeText, textTrackName)
	textTrack, err := sf.GetTrack("text", textTrackName)
	if err != nil {
		return fmt.Errorf("获取文本轨道失败: %w", err)
	}
	for _, entry := range entries {
		textStyle := segment.NewTextStyle()
		textStyle.Size = 24.0
		textStyle.Color = [3]float64{1.0, 1.0, 1.0}
		textStyle.Bold = true
		textStyle.Align = 1
		clipSettings := segment.NewClipSettingsWithParams(1.0, 0.0, 1.0, 1.0, 0.0, -0.8, false, false)

		textID := uuid.New().String()
		textMaterial := map[string]interface{}{
			"add_type":                     2,
			"alignment":                    1,
			"background_alpha":             1.0,
			"background_color":             "",
			"background_height":            1.0,
			"background_horizontal_offset": 0.0,
			"background_round_radius":      0.0,
			"background_vertical_offset":   0.0,
			"background_width":             1.0,
			"bold_width":                   0.0,
			"border_color":                 "",
			"border_width":                 0.08,
			"check_flag":                   7,
			"content":                      fmt.Sprintf("<font id=\"%s\" path=\"/Applications/VideoFusion-macOS.app/Contents/Resources/Font/SystemFont/zh-hans.ttf\"><color=(1.000000, 1.000000, 1.000000, 1.000000)><size=5.000000>%s</size></color></font>", uuid.New().String(), strings.ReplaceAll(entry.Text, "\n", "\u0001")),
			"font_category_id":             "",
			"font_category_name":           "",
			"font_id":                      "",
			"font_name":                    "",
			"font_path":                    "/Applications/VideoFusion-macOS.app/Contents/Resources/Font/SystemFont/zh-hans.ttf",
			"font_resource_id":             "",
			"font_size":                    5.0,
			"font_title":                   "none",
			"font_url":                     "",
			"fonts":                        []interface{}{},
			"global_alpha":                 1.0,
			"has_shadow":                   false,
			"id":                           textID,
			"initial_scale":                1.0,
			"is_rich_text":                 false,
			"italic_degree":                0,
			"ktv_color":                    "",
			"layer_weight":                 1,
			"letter_spacing":               0.0,
			"line_spacing":                 0.02,
			"recognize_type":               0,
			"shadow_alpha":                 0.8,
			"shadow_angle":                 -45.0,
			"shadow_color":                 "",
			"shadow_distance":              8.0,
			"shadow_point":                 map[string]interface{}{"x": 1.0182337649086284, "y": -1.0182337649086284},
			"shadow_smoothing":             1.0,
			"shape_clip_x":                 false,
			"shape_clip_y":                 false,
			"style_name":                   "",
			"sub_type":                     0,
			"text_alpha":                   1.0,
			"text_color":                   "#FFFFFF",
			"text_size":                    30,
			"text_to_audio_ids":            []interface{}{},
			"type":                         "subtitle",
			"typesetting":                  0,
			"underline":                    false,
			"underline_offset":             0.22,
			"underline_width":              0.05,
			"use_effect_default_color":     true,
		}
		sf.Materials.Texts = append(sf.Materials.Texts, textMaterial)

		seg := segment.NewTextSegment(entry.Text, types.NewTimerange(entry.Start, entry.End-entry.Start), "", textStyle, clipSettings)
		seg.MaterialID = textID
		textTrack.AddSegment(seg)
	}
	return nil
}

// writeDraftAuxFiles 写出剪映草稿所需的辅助 json
func writeDraftAuxFiles(projectDir, draftInfoPath string, mediaPaths []string) error {
	// draft_virtual_store.json
	vs := createVirtualStore(draftInfoPath)
	vsBytes, err := json.Marshal(vs)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(projectDir, "draft_virtual_store.json"), vsBytes, 0o644); err != nil {
		return err
	}

	// draft_agency_config.json
	agency := &AgencyConfig{Materials: []map[string]interface{}{}, UseConverter: false, VideoResolution: 720}
	for _, p := range mediaPaths {
		agency.Materials = append(agency.Materials, map[string]interface{}{"source_path": cleanPath(p), "use_converter": true})
	}
	agencyBytes, _ := json.Marshal(agency)
	if err := os.WriteFile(filepath.Join(projectDir, "draft_agency_config.json"), agencyBytes, 0o644); err != nil {
		return err
	}

	// draft_meta_info.json
	meta := createMetaInfo()
	metaBytes, _ := json.Marshal(meta)
	if err := os.WriteFile(filepath.Join(projectDir, "draft_meta_info.json"), metaBytes, 0o644); err != nil {
		return err
	}

	// template.tmp
	if err := os.WriteFile(filepath.Join(projectDir, "template.tmp"), []byte("{}"), 0o644); err != nil {
		return err
	}
	return nil
}

// installDraftToJianying 把草稿复制到剪映草稿目录并更新 root_meta_info.json
func installDraftToJianying(projectDir, projectName, draftRootOverride, coverPath string, durationMs int64) (string, error) {
	draftRoot := draftRootOverride
	if draftRoot == "" {
		root, err := findJianyingDraftFolder()
		if err != nil {
			return "", err
		}
		draftRoot = root
	}
	if err := os.MkdirAll(draftRoot, 0o755); err != nil {
		return "", err
	}
	targetDir := filepath.Join(draftRoot, projectName)
	if err := os.RemoveAll(targetDir); err != nil {
		return "", err
	}
	if err := copyDirRecursive(projectDir, targetDir); err != nil {
		return "", err
	}
	// 关键：剪映（VideoFusion）是 App Sandbox 应用，只能读取用户授权目录及 ~/Movies 等容器目录，
	// 无法访问 /Users/apple/code/... 下的流水线输出目录。因此安装后必须把草稿里所有素材绝对路径
	// 从导出目录重写到剪映草稿目录内（素材已随 copyDirRecursive 一起复制过去），否则剪映里
	// 图片/音频会全部显示为“素材丢失”，只有内嵌的字幕文本还在。
	if err := relocateDraftPaths(targetDir, projectDir, targetDir); err != nil {
		return "", fmt.Errorf("重写草稿素材路径失败: %w", err)
	}

	// 更新 root_meta_info.json（剪映 3.x 格式：all_draft_store 数组；先备份原文件）
	rootMetaPath := filepath.Join(draftRoot, "root_meta_info.json")
	nowUs := time.Now().UnixMicro()
	draftID := strings.ToUpper(uuid.New().String())
	cover := filepath.Join(targetDir, "draft_cover.jpg")
	entry := map[string]interface{}{
		"draft_cloud_last_action_download":   false,
		"draft_cloud_purchase_info":          "",
		"draft_cloud_template_id":            "",
		"draft_cloud_tutorial_info":          "",
		"draft_cloud_videocut_purchase_info": "",
		"draft_cover":                        cover,
		"draft_fold_path":                    targetDir,
		"draft_id":                           draftID,
		"draft_json_file":                    filepath.Join(targetDir, "draft_info.json"),
		"draft_name":                         projectName,
		"draft_root_path":                    draftRoot,
		"draft_timeline_materials_size":      dirSize(targetDir),
		"tm_draft_cloud_completed":           "",
		"tm_draft_cloud_modified":            0,
		"tm_draft_create":                    nowUs,
		"tm_draft_modified":                  nowUs,
		"tm_duration":                        durationMs * 1000,
	}

	rootMeta := map[string]interface{}{
		"all_draft_store": []interface{}{},
		"draft_ids":       0,
		"root_path":       draftRoot,
	}
	if data, err := os.ReadFile(rootMetaPath); err == nil {
		_ = os.WriteFile(rootMetaPath+".bak", data, 0o644)
		var existing map[string]interface{}
		if json.Unmarshal(data, &existing) == nil {
			rootMeta = existing
		}
	}
	var allDrafts []interface{}
	if arr, ok := rootMeta["all_draft_store"].([]interface{}); ok {
		allDrafts = arr
	}
	// 同名草稿替换旧记录
	filtered := make([]interface{}, 0, len(allDrafts)+1)
	for _, d := range allDrafts {
		if dm, ok := d.(map[string]interface{}); ok {
			if name, _ := dm["draft_name"].(string); name == projectName {
				continue
			}
		}
		filtered = append(filtered, d)
	}
	filtered = append(filtered, entry)
	rootMeta["all_draft_store"] = filtered
	rootMeta["root_path"] = draftRoot
	if _, ok := rootMeta["draft_ids"]; !ok {
		rootMeta["draft_ids"] = 0
	}
	metaBytes, err := json.MarshalIndent(rootMeta, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(rootMetaPath, metaBytes, 0o644); err != nil {
		return "", err
	}
	return targetDir, nil
}

// relocateDraftPaths 把草稿目录内 json 文件中的素材绝对路径从 fromDir 前缀替换为 toDir 前缀。
// 覆盖 draft_info.json（materials.videos/audios 等的 path）与 draft_agency_config.json（marterials.source_path）。
func relocateDraftPaths(draftDir, fromDir, toDir string) error {
	fromDir = filepath.Clean(fromDir)
	toDir = filepath.Clean(toDir)
	if fromDir == toDir {
		return nil
	}
	fromPrefix := fromDir + string(os.PathSeparator)
	replace := func(s string) string {
		if s == fromDir {
			return toDir
		}
		if strings.HasPrefix(s, fromPrefix) {
			return filepath.Join(toDir, s[len(fromPrefix):])
		}
		return s
	}

	// draft_info.json：递归替换所有字符串值（素材 path 都在 materials.*[].path）
	draftInfoPath := filepath.Join(draftDir, "draft_info.json")
	data, err := os.ReadFile(draftInfoPath)
	if err != nil {
		return err
	}
	var info interface{}
	if err := json.Unmarshal(data, &info); err != nil {
		return fmt.Errorf("解析 draft_info.json 失败: %w", err)
	}
	var walk func(v interface{}) interface{}
	walk = func(v interface{}) interface{} {
		switch t := v.(type) {
		case string:
			return replace(t)
		case []interface{}:
			for i := range t {
				t[i] = walk(t[i])
			}
			return t
		case map[string]interface{}:
			for k := range t {
				t[k] = walk(t[k])
			}
			return t
		default:
			return v
		}
	}
	info = walk(info)
	out, err := json.Marshal(info)
	if err != nil {
		return err
	}
	if err := os.WriteFile(draftInfoPath, out, 0o644); err != nil {
		return err
	}

	// draft_agency_config.json：source_path
	agencyPath := filepath.Join(draftDir, "draft_agency_config.json")
	if adata, err := os.ReadFile(agencyPath); err == nil {
		var agency map[string]interface{}
		if json.Unmarshal(adata, &agency) == nil {
			if arr, ok := agency["marterials"].([]interface{}); ok {
				for _, item := range arr {
					if m, ok := item.(map[string]interface{}); ok {
						if sp, ok := m["source_path"].(string); ok {
							m["source_path"] = replace(sp)
						}
					}
				}
			}
			if b, err := json.Marshal(agency); err == nil {
				if err := os.WriteFile(agencyPath, b, 0o644); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// dirSize 计算目录内文件总大小（字节）
func dirSize(dir string) int64 {
	var total int64
	_ = filepath.Walk(dir, func(_ string, info os.FileInfo, err error) error {
		if err == nil && info != nil && !info.IsDir() {
			total += info.Size()
		}
		return nil
	})
	return total
}

func copyDirRecursive(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		return copyFile(path, target)
	})
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
