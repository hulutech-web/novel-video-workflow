// Package mingimage 封装 stable-diffusion.cpp (sd-server) 提供的 HTTP 服务（可用 scripts/sdserver/start-sdserver.sh 启动），
// 用于 Ming-Image 0.2 Design + Ling-Mini-2.0 文生图。
//
// 支持两种调用方式：
//   - async（默认）：POST /sdcpp/v1/img_gen 提交任务 → 轮询 /sdcpp/v1/jobs/{id}，可拿到 progress.stage
//   - sync：POST /sdapi/v1/txt2img（A1111 兼容），阻塞直到出图
package mingimage

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.uber.org/zap"

	"novel-video-workflow/pkg/config"
)

// Client sd-server 客户端
type Client struct {
	BaseURL      string
	Mode         string // async | sync
	Logger       *zap.Logger
	HTTPClient   *http.Client
	PollInterval time.Duration
}

// NewClient 创建 sd-server 客户端
func NewClient(cfg config.MingImageConfig, logger *zap.Logger) *Client {
	if cfg.BaseURL == "" {
		cfg.BaseURL = "http://127.0.0.1:1235"
	}
	if logger == nil {
		logger = zap.NewNop()
	}
	return &Client{
		BaseURL:      strings.TrimRight(cfg.BaseURL, "/"),
		Mode:         strings.ToLower(cfg.Mode),
		Logger:       logger,
		HTTPClient:   &http.Client{},
		PollInterval: cfg.PollInterval(),
	}
}

// GenerateRequest 单张图生成请求
type GenerateRequest struct {
	Prompt    string
	Negative  string
	Width     int
	Height    int
	Steps     int
	FlowShift float64
	CFGScale  float64
	Sampler   string
	Scheduler string
	Seed      int
}

// GenerateResult 生成结果
type GenerateResult struct {
	ImageBase64 string
	Seed        int
	JobID       string
	Duration    time.Duration
	Info        string
}

// ProgressFunc 生成进度回调（stage: loading/conditioning/sampling/vae_decode/encoding/completed）
type ProgressFunc func(stage string, completed, total int, unit string)

// Health 检查 sd-server 是否可用
func (c *Client) Health(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/sdcpp/v1/capabilities", nil)
	if err != nil {
		return err
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("连接 Ming-Image sd-server 失败 (%s): %w", c.BaseURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("sd-server capabilities 返回 %d: %s", resp.StatusCode, truncate(string(body), 300))
	}
	return nil
}

// Generate 生成一张图片（按配置选择 async / sync）
func (c *Client) Generate(ctx context.Context, req GenerateRequest, onProgress ProgressFunc) (*GenerateResult, error) {
	if req.Width <= 0 || req.Height <= 0 {
		return nil, fmt.Errorf("图片尺寸无效: %dx%d", req.Width, req.Height)
	}
	if req.Width%16 != 0 || req.Height%16 != 0 {
		return nil, fmt.Errorf("Ming-Image 要求宽高为 16 的倍数，当前 %dx%d", req.Width, req.Height)
	}
	if c.Mode == "sync" {
		return c.generateSync(ctx, req)
	}
	return c.generateAsync(ctx, req, onProgress)
}

type asyncSubmitRequest struct {
	Prompt         string           `json:"prompt"`
	NegativePrompt string           `json:"negative_prompt,omitempty"`
	Width          int              `json:"width"`
	Height         int              `json:"height"`
	Seed           int              `json:"seed"`
	BatchCount     int              `json:"batch_count"`
	SampleParams   asyncSampleParam `json:"sample_params"`
	OutputFormat   string           `json:"output_format"`
}

type asyncSampleParam struct {
	Scheduler    string         `json:"scheduler"`
	SampleMethod string         `json:"sample_method"`
	SampleSteps  int            `json:"sample_steps"`
	FlowShift    float64        `json:"flow_shift"`
	Guidance     asyncGuidance  `json:"guidance"`
}

type asyncGuidance struct {
	TextCFG float64 `json:"txt_cfg"`
}

type asyncSubmitResponse struct {
	ID      string `json:"id"`
	Status  string `json:"status"`
	PollURL string `json:"poll_url"`
	Error   any    `json:"error"`
}

type asyncJobResponse struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	Error    any    `json:"error"`
	Progress *struct {
		Stage     string `json:"stage"`
		Completed *int   `json:"completed"`
		Total     *int   `json:"total"`
		Unit      string `json:"unit"`
	} `json:"progress"`
	Result *struct {
		Images []struct {
			B64JSON        string `json:"b64_json"`
			GenerationInfo string `json:"generation_info"`
			Index          int    `json:"index"`
		} `json:"images"`
		OutputFormat string `json:"output_format"`
	} `json:"result"`
}

func (c *Client) generateAsync(ctx context.Context, req GenerateRequest, onProgress ProgressFunc) (*GenerateResult, error) {
	start := time.Now()
	payload := asyncSubmitRequest{
		Prompt:         req.Prompt,
		NegativePrompt: req.Negative,
		Width:          req.Width,
		Height:         req.Height,
		Seed:           req.Seed,
		BatchCount:     1,
		SampleParams: asyncSampleParam{
			Scheduler:    req.Scheduler,
			SampleMethod: req.Sampler,
			SampleSteps:  req.Steps,
			FlowShift:    req.FlowShift,
			Guidance:     asyncGuidance{TextCFG: req.CFGScale},
		},
		OutputFormat: "png",
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/sdcpp/v1/img_gen", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("提交生图任务失败: %w", err)
	}
	respBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusAccepted {
		return nil, fmt.Errorf("提交生图任务返回 %d: %s", resp.StatusCode, truncate(string(respBody), 500))
	}
	var submit asyncSubmitResponse
	if err := json.Unmarshal(respBody, &submit); err != nil {
		return nil, fmt.Errorf("解析生图任务响应失败: %w (%s)", err, truncate(string(respBody), 300))
	}
	if submit.ID == "" {
		return nil, fmt.Errorf("生图任务未返回 id: %s", truncate(string(respBody), 300))
	}

	pollURL := submit.PollURL
	if pollURL == "" {
		pollURL = "/sdcpp/v1/jobs/" + submit.ID
	}
	if !strings.HasPrefix(pollURL, "http") {
		pollURL = c.BaseURL + pollURL
	}

	lastStage := ""
	lastCompleted := -1
	ticker := time.NewTicker(c.PollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			// 尽力取消远端任务
			c.cancelJob(submit.ID)
			return nil, fmt.Errorf("等待生图任务超时或被取消: %w", ctx.Err())
		case <-ticker.C:
		}

		job, err := c.pollJob(ctx, pollURL)
		if err != nil {
			return nil, err
		}
		if job.Progress != nil {
			completed, total := 0, 0
			if job.Progress.Completed != nil {
				completed = *job.Progress.Completed
			}
			if job.Progress.Total != nil {
				total = *job.Progress.Total
			}
			// 仅在阶段变化或采样步数推进时回调，避免重复刷屏
			if onProgress != nil && (job.Progress.Stage != lastStage || completed != lastCompleted) {
				onProgress(job.Progress.Stage, completed, total, job.Progress.Unit)
			}
			lastStage = job.Progress.Stage
			lastCompleted = completed
		}

		switch job.Status {
		case "completed":
			if job.Result == nil || len(job.Result.Images) == 0 || job.Result.Images[0].B64JSON == "" {
				return nil, fmt.Errorf("生图任务 %s 已完成但没有返回图片", submit.ID)
			}
			if onProgress != nil {
				onProgress("completed", 1, 1, "image")
			}
			return &GenerateResult{
				ImageBase64: job.Result.Images[0].B64JSON,
				Seed:        req.Seed,
				JobID:       submit.ID,
				Duration:    time.Since(start),
				Info:        job.Result.Images[0].GenerationInfo,
			}, nil
		case "failed", "error", "cancelled", "canceled":
			return nil, fmt.Errorf("生图任务 %s 失败: %v", submit.ID, job.Error)
		}
	}
}

func (c *Client) pollJob(ctx context.Context, pollURL string) (*asyncJobResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pollURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("轮询生图任务失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("轮询生图任务返回 %d: %s", resp.StatusCode, truncate(string(body), 300))
	}
	var job asyncJobResponse
	if err := json.Unmarshal(body, &job); err != nil {
		return nil, fmt.Errorf("解析生图任务状态失败: %w", err)
	}
	return &job, nil
}

func (c *Client) cancelJob(jobID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/sdcpp/v1/jobs/"+jobID+"/cancel", nil)
	if err != nil {
		return
	}
	if resp, err := c.HTTPClient.Do(req); err == nil {
		resp.Body.Close()
	}
}

type syncRequest struct {
	Prompt         string  `json:"prompt"`
	NegativePrompt string  `json:"negative_prompt,omitempty"`
	Width          int     `json:"width"`
	Height         int     `json:"height"`
	Steps          int     `json:"steps"`
	CFGScale       float64 `json:"cfg_scale"`
	Seed           int     `json:"seed"`
}

type syncResponse struct {
	Images []string `json:"images"`
	Info   string   `json:"info"`
}

func (c *Client) generateSync(ctx context.Context, req GenerateRequest) (*GenerateResult, error) {
	start := time.Now()
	payload := syncRequest{
		Prompt:         req.Prompt,
		NegativePrompt: req.Negative,
		Width:          req.Width,
		Height:         req.Height,
		Steps:          req.Steps,
		CFGScale:       req.CFGScale,
		Seed:           req.Seed,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/sdapi/v1/txt2img", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("请求 Ming-Image txt2img 失败: %w", err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Ming-Image txt2img 返回 %d: %s", resp.StatusCode, truncate(string(respBody), 500))
	}
	var out syncResponse
	if err := json.Unmarshal(respBody, &out); err != nil {
		return nil, fmt.Errorf("解析 txt2img 响应失败: %w", err)
	}
	if len(out.Images) == 0 || out.Images[0] == "" {
		return nil, fmt.Errorf("Ming-Image 返回的图片数量为 0")
	}
	return &GenerateResult{
		ImageBase64: out.Images[0],
		Seed:        req.Seed,
		Duration:    time.Since(start),
		Info:        out.Info,
	}, nil
}

// SaveImage 把 base64 PNG 保存到 filePath（自动创建目录）
func SaveImage(b64, filePath string) error {
	if idx := strings.Index(b64, ","); idx >= 0 && strings.HasPrefix(b64, "data:") {
		b64 = b64[idx+1:]
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil {
		return fmt.Errorf("解码图片 base64 失败: %w", err)
	}
	if len(data) == 0 {
		return fmt.Errorf("图片数据为空")
	}
	if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
		return fmt.Errorf("创建图片目录失败: %w", err)
	}
	if err := os.WriteFile(filePath, data, 0o644); err != nil {
		return fmt.Errorf("写入图片失败: %w", err)
	}
	return nil
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "..."
}
