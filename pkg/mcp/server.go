package mcp

import (
	"context"

	mcp_server "github.com/mark3labs/mcp-go/server"
	"go.uber.org/zap"
)

// Server 封装 MCP 服务器（stdio 模式），当前只暴露新工作流工具。
type Server struct {
	server  *mcp_server.MCPServer
	logger  *zap.Logger
	handler *Handler
}

// NewServer 创建 MCP 服务器并注册工具
func NewServer(logger *zap.Logger) (*Server, error) {
	if logger == nil {
		logger = zap.NewNop()
	}
	mcpServer := mcp_server.NewMCPServer(
		"novel-video-workflow-server",
		"2.0.0",
		mcp_server.WithToolCapabilities(true),
		mcp_server.WithRecovery(),
	)

	s := &Server{
		server: mcpServer,
		logger: logger,
	}
	s.handler = NewHandler(s.server, logger)
	s.handler.RegisterTools()
	return s, nil
}

// Start 以 stdio 模式启动 MCP 服务
func (s *Server) Start(ctx context.Context) error {
	if err := mcp_server.ServeStdio(s.server); err != nil {
		s.logger.Error("Failed to start MCP server", zap.Error(err))
		return err
	}
	return nil
}

// GetToolNames 返回已注册的工具名
func (s *Server) GetToolNames() []string {
	return s.handler.GetToolNames()
}

// GetHandler 返回工具处理器
func (s *Server) GetHandler() *Handler {
	return s.handler
}
