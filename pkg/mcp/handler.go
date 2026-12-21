package mcp

import (
	"go.uber.org/zap"

	mcp_server "github.com/mark3labs/mcp-go/server"
)

// Handler 负责向 MCP 服务器注册新工作流工具。
type Handler struct {
	server    *mcp_server.MCPServer
	logger    *zap.Logger
	toolNames []string
}

// NewHandler 创建 MCP 工具处理器
func NewHandler(server *mcp_server.MCPServer, logger *zap.Logger) *Handler {
	if logger == nil {
		logger = zap.NewNop()
	}
	return &Handler{
		server:    server,
		logger:    logger,
		toolNames: make([]string, 0),
	}
}

// RegisterTools 注册新工作流工具（run_chapter_pipeline）
func (h *Handler) RegisterTools() {
	h.registerPipelineTool()

	h.logger.Info("MCP tools registered",
		zap.Int("tool_count", len(h.toolNames)),
		zap.Strings("tools", h.toolNames))
}

// GetToolNames 返回已注册的工具名
func (h *Handler) GetToolNames() []string {
	return h.toolNames
}
