package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"novel-video-workflow/cmd/web_server"
	"novel-video-workflow/pkg/config"
	"novel-video-workflow/pkg/mcp"
	"novel-video-workflow/pkg/tools/indextts2"
	"novel-video-workflow/pkg/tools/lmstudio"
	"novel-video-workflow/pkg/tools/mingimage"

	"go.uber.org/zap"
)

func main() {
	fmt.Println("启动小说视频工作流系统...")

	// 先加载配置（同时写入全局 viper，供 database.path 等读取）
	cfg, err := config.Load("")
	if err != nil {
		fmt.Printf("⚠️  加载配置失败，使用内置默认配置: %v\n", err)
		cfg = config.Default()
	}

	// 创建用于协调服务关闭的通道
	mcpDone := make(chan bool, 1)
	webDone := make(chan bool, 1)

	// 启动 MCP 服务器
	go func() {
		runMCPModeBackground(cfg)
		mcpDone <- true
	}()

	// 启动 Web 服务器
	go func() {
		runWebModeBackground()
		webDone <- true
	}()

	fmt.Println("MCP 服务器和 Web 服务器正在后台运行...")
	fmt.Println("- MCP 服务器: 供 AI 代理和其他客户端调用（工具 run_chapter_pipeline）")
	fmt.Println("- Web 服务器: http://localhost:8080 供用户界面操作")
	fmt.Println("按 Ctrl+C 停止服务")

	// 等待退出信号
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	<-sigChan

	fmt.Println("\n正在关闭服务器...")

	// 等待服务关闭完成
	select {
	case <-mcpDone:
	case <-time.After(5 * time.Second):
		fmt.Println("MCP 服务器关闭超时")
	}

	select {
	case <-webDone:
	case <-time.After(5 * time.Second):
		fmt.Println("Web 服务器关闭超时")
	}

	fmt.Println("服务器已关闭")
}

func runMCPModeBackground(cfg *config.Config) {
	fmt.Println("启动 MCP 服务器模式...")
	// 检查服务可用性（仅提示，不阻塞启动）
	fmt.Println("正在检查服务可用性...")
	unavailableServices := runSelfCheck(cfg)
	if len(unavailableServices) > 0 {
		fmt.Printf("⚠️  以下依赖服务不可用: %v\n", unavailableServices)
		fmt.Println("相关阶段会失败并给出明确错误；修复服务后重跑即可（已完成的阶段会自动跳过）。")
	}

	logger, _ := zap.NewProduction()
	defer logger.Sync()

	mcpServer, err := mcp.NewServer(logger)
	if err != nil {
		logger.Fatal("创建MCP服务器失败", zap.Error(err))
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := mcpServer.Start(ctx); err != nil {
		logger.Fatal("MCP服务器启动失败", zap.Error(err))
	}
}

func runWebModeBackground() {
	fmt.Println("启动 Web 服务器模式...")
	web_server.StartServer()
}

// runSelfCheck 执行自检：检查新工作流依赖的服务（LM Studio / Ming-Image sd-server / IndexTTS 2.5 / 参考音频）。
func runSelfCheck(cfg *config.Config) []string {
	fmt.Println("🔍 执行自检程序...")

	logger, err := zap.NewProduction()
	if err != nil {
		logger = zap.NewNop()
	}
	defer logger.Sync()

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	lm := lmstudio.NewClient(cfg.Services.LMStudio, logger)
	img := mingimage.NewClient(cfg.Services.MingImage, logger)
	tts := indextts2.NewCLIRunner(cfg.Services.IndexTTS, logger)

	checks := []struct {
		name string
		fn   func() error
	}{
		{"LM Studio (" + cfg.Services.LMStudio.BaseURL + " / " + cfg.Services.LMStudio.Model + ")", func() error { return lm.Health(ctx) }},
		{"Ming-Image sd-server (" + cfg.Services.MingImage.BaseURL + ")", func() error { return img.Health(ctx) }},
		{"IndexTTS 2.5 CLI (" + cfg.Services.IndexTTS.ProjectDir + ")", func() error { return tts.Health(ctx) }},
		{"参考音频文件", checkRefAudio},
	}

	var unavailable []string
	for _, c := range checks {
		fmt.Printf("  📋 检查%s...", c.name)
		if err := c.fn(); err != nil {
			fmt.Printf(" ❌ (%v)\n", err)
			unavailable = append(unavailable, c.name)
		} else {
			fmt.Printf(" ✅\n")
		}
	}

	if len(unavailable) > 0 {
		fmt.Printf("⚠️  以下服务不可用: %v\n", unavailable)
	} else {
		fmt.Println("✅ 新工作流所需服务均正常")
	}

	return unavailable
}

// checkRefAudio 检查参考音频文件
func checkRefAudio() error {
	paths := []string{
		"./assets/ref_audio/ref.m4a",
		"./assets/ref_audio/音色.m4a",
	}

	for _, path := range paths {
		if info, err := os.Stat(path); err == nil && info.Size() > 1024 {
			return nil
		}
	}

	return fmt.Errorf("未找到有效的参考音频文件")
}
