// Package lmstudio 封装 LM Studio 的 OpenAI 兼容接口（/v1/models、/v1/chat/completions），
// 新工作流用它加载 Z-Image-Engineer 模型完成分镜规划与提示词生成。
package lmstudio

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"go.uber.org/zap"

	"novel-video-workflow/pkg/config"
)

// Message 一条对话消息
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Client LM Studio 客户端
type Client struct {
	BaseURL     string
	Model       string
	APIKey      string
	Temperature float64
	MaxTokens   int
	Logger      *zap.Logger
	HTTPClient  *http.Client
}

// NewClient 创建 LM Studio 客户端
func NewClient(cfg config.LMStudioConfig, logger *zap.Logger) *Client {
	if cfg.BaseURL == "" {
		cfg.BaseURL = "http://127.0.0.1:1234"
	}
	if logger == nil {
		logger = zap.NewNop()
	}
	return &Client{
		BaseURL:     strings.TrimRight(cfg.BaseURL, "/"),
		Model:       cfg.Model,
		APIKey:      cfg.APIKey,
		Temperature: cfg.Temperature,
		MaxTokens:   cfg.MaxTokens,
		Logger:      logger,
		HTTPClient:  &http.Client{Timeout: cfg.Timeout()},
	}
}

type modelsResponse struct {
	Data []struct {
		ID string `json:"id"`
	} `json:"data"`
}

// ListModels 列出当前 LM Studio 服务可用的模型 id
func (c *Client) ListModels(ctx context.Context) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/v1/models", nil)
	if err != nil {
		return nil, err
	}
	c.setAuth(req)
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连接 LM Studio 失败 (%s): %w", c.BaseURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("LM Studio /v1/models 返回 %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out modelsResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("解析 LM Studio 模型列表失败: %w", err)
	}
	ids := make([]string, 0, len(out.Data))
	for _, m := range out.Data {
		ids = append(ids, m.ID)
	}
	return ids, nil
}

// Health 检查服务可用且配置的模型已加载（LM Studio 默认开启 JIT，模型出现在列表中即可）
func (c *Client) Health(ctx context.Context) error {
	ids, err := c.ListModels(ctx)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return fmt.Errorf("LM Studio 没有可用模型")
	}
	if c.Model == "" {
		return nil
	}
	for _, id := range ids {
		if id == c.Model {
			return nil
		}
	}
	// 允许配置的是模糊名（如 z-image-engineer-v6 对应 mradermacher/Z-Image-Engineer-V6-GGUF）
	lowerModel := strings.ToLower(c.Model)
	for _, id := range ids {
		if strings.Contains(strings.ToLower(id), lowerModel) {
			return nil
		}
	}
	return fmt.Errorf("LM Studio 中未找到模型 %q，当前可用: %v", c.Model, ids)
}

type chatRequest struct {
	Model       string    `json:"model"`
	Messages    []Message `json:"messages"`
	Temperature float64   `json:"temperature,omitempty"`
	MaxTokens   int       `json:"max_tokens,omitempty"`
	Stream      bool      `json:"stream"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Role             string `json:"role"`
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

// Chat 发送 system + user 对话并返回助手文本
func (c *Client) Chat(ctx context.Context, system, user string) (string, error) {
	msgs := make([]Message, 0, 2)
	if system != "" {
		msgs = append(msgs, Message{Role: "system", Content: system})
	}
	msgs = append(msgs, Message{Role: "user", Content: user})
	return c.ChatMessages(ctx, msgs)
}

// ChatMessages 发送多轮消息并返回助手文本
func (c *Client) ChatMessages(ctx context.Context, messages []Message) (string, error) {
	payload := chatRequest{
		Model:       c.Model,
		Messages:    messages,
		Temperature: c.Temperature,
		MaxTokens:   c.MaxTokens,
		Stream:      false,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	c.setAuth(req)

	c.Logger.Debug("LM Studio chat 请求",
		zap.String("model", c.Model),
		zap.Int("messages", len(messages)))

	start := time.Now()
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("LM Studio 请求失败 (%s): %w", c.BaseURL, err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("读取 LM Studio 响应失败: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("LM Studio 返回 %d: %s", resp.StatusCode, truncate(string(respBody), 500))
	}

	var out chatResponse
	if err := json.Unmarshal(respBody, &out); err != nil {
		return "", fmt.Errorf("解析 LM Studio 响应失败: %w", err)
	}
	if out.Error != nil && out.Error.Message != "" {
		return "", fmt.Errorf("LM Studio 错误: %s", out.Error.Message)
	}
	if len(out.Choices) == 0 {
		return "", fmt.Errorf("LM Studio 返回空 choices")
	}
	content := strings.TrimSpace(out.Choices[0].Message.Content)
	if content == "" {
		if rc := strings.TrimSpace(out.Choices[0].Message.ReasoningContent); rc != "" {
			return rc, nil
		}
		return "", fmt.Errorf("LM Studio 返回空内容")
	}

	c.Logger.Info("LM Studio chat 完成",
		zap.Duration("elapsed", time.Since(start)),
		zap.Int("prompt_tokens", out.Usage.PromptTokens),
		zap.Int("completion_tokens", out.Usage.CompletionTokens))
	return content, nil
}

func (c *Client) setAuth(req *http.Request) {
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "..."
}
