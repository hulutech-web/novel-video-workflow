package web_server

import (
	"context"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"novel-video-workflow/pkg/broadcast"
	"novel-video-workflow/pkg/config"
	"novel-video-workflow/pkg/database"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"go.uber.org/zap"
)

var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool {
		return true
	},
}

// 存储WebSocket连接
var clients = make(map[*websocket.Conn]bool)

// Gin路由处理函数
func homePage(c *gin.Context) {
	// 获取项目根目录 - 使用固定路径方式
	wd, err := os.Getwd()
	if err != nil {
		log.Printf("无法获取当前工作目录: %v", err)
		c.String(http.StatusInternalServerError, "服务器内部错误")
		return
	}

	// 检查当前工作目录是否包含templates目录
	templatePath := filepath.Join(wd, "templates", "index.html")
	if _, err := os.Stat(templatePath); os.IsNotExist(err) {
		// 如果当前工作目录下没有，尝试上两级目录（项目根目录）
		projectRoot := filepath.Dir(filepath.Dir(wd))
		templatePath = filepath.Join(projectRoot, "templates", "index.html")

		if _, err := os.Stat(templatePath); os.IsNotExist(err) {
			log.Printf("模板文件不存在: %s", templatePath)
			c.String(http.StatusInternalServerError, "模板文件不存在")
			return
		}
	}

	tmpl := template.Must(template.New("index.html").ParseFiles(templatePath))

	if err := tmpl.Execute(c.Writer, nil); err != nil {
		log.Printf("执行模板失败: %v", err)
		c.String(http.StatusInternalServerError, "模板执行失败")
		return
	}
}

func wsEndpoint(c *gin.Context) {
	ws, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		log.Printf("WebSocket upgrade error: %v", err)
		return
	}

	defer func() {
		log.Printf("WebSocket connection closing")
		ws.Close()
	}()

	clientChan := broadcast.GlobalBroadcastService.RegisterClient(ws)

	defer func() {
		log.Printf("Unregistering client from broadcast service")
		client := &broadcast.Client{Conn: ws, Send: clientChan}
		broadcast.GlobalBroadcastService.UnregisterClient(client)
	}()

	messageGoroutineDone := make(chan bool, 1)
	go func() {
		defer func() {
			log.Printf("Goroutine handling broadcast messages ending")
			messageGoroutineDone <- true
		}()

		for {
			select {
			case message, ok := <-clientChan:
				if !ok {
					log.Printf("Client channel closed, exiting message loop")
					return
				}
				if err := ws.WriteJSON(message); err != nil {
					log.Printf("Error sending message to client: %v", err)
					return
				}
			}
		}
	}()

	for {
		var msg map[string]interface{}
		err := ws.ReadJSON(&msg)
		if err != nil {
			log.Printf("WebSocket read error: %v", err)
			break
		}
	}

	<-messageGoroutineDone
	log.Printf("WebSocket connection fully closed and cleaned up")
}

func webServerMain() {
	// 初始化全局广播服务
	broadcast.GlobalBroadcastService = broadcast.NewBroadcastService()
	var wg sync.WaitGroup
	wg.Add(1)
	go broadcast.GlobalBroadcastService.Start(&wg)

	gin.SetMode(gin.ReleaseMode)
	r := gin.Default()

	// 加载配置（同步 database.path 到全局 viper）并初始化数据库，供「成片记录」等接口使用
	if _, err := config.Load(""); err != nil {
		log.Printf("警告: 加载配置失败，使用默认配置: %v", err)
	}
	dbLogger, _ := zap.NewProduction()
	if err := database.InitDatabaseFromConfig(dbLogger); err != nil {
		log.Printf("警告: 数据库初始化失败: %v", err)
	}

	// 获取项目根目录的绝对路径
	wd, err := os.Getwd()
	if err != nil {
		log.Fatal("无法获取当前工作目录:", err)
	}
	projectRoot := wd

	// 如果是从子目录运行的，需要调整到项目根目录
	if strings.HasSuffix(wd, "/cmd/web_server") {
		projectRoot = filepath.Dir(filepath.Dir(wd))
	}

	// 页面与 WebSocket
	r.GET("/", homePage)
	r.GET("/ws", wsEndpoint)

	// 新工作流（镜头为核心）API
	r.GET("/api/pipeline/chapters", apiPipelineChapters)
	r.POST("/api/pipeline/run", apiPipelineRun)
	r.GET("/api/pipeline/status", apiPipelineStatus)
	r.GET("/api/pipeline/jobs", apiPipelineJobs)
	r.GET("/api/pipeline/health", apiPipelineHealth)
	r.GET("/api/pipeline/config", apiPipelineConfig)
	r.GET("/api/pipeline/records", apiPipelineRecords)
	r.POST("/api/pipeline/jianying", apiPipelineJianying)

	// 文件管理 API
	r.GET("/api/files/list", fileListHandler)
	r.GET("/api/files/content", fileContentHandler)
	r.DELETE("/api/files/delete", fileDeleteHandler)
	r.POST("/api/files/upload", fileUploadHandler)

	// 静态文件服务
	inputPath := filepath.Join(projectRoot, "input")
	outputPath := filepath.Join(projectRoot, "output")
	assetsPath := filepath.Join(projectRoot, "assets")
	templatePath := filepath.Join(projectRoot, "templates")

	os.MkdirAll(inputPath, 0755)
	os.MkdirAll(outputPath, 0755)
	os.MkdirAll(assetsPath, 0755)
	os.MkdirAll(templatePath, 0755)

	r.StaticFile("/logo.png", filepath.Join(projectRoot, "logo.png"))
	r.Static("/files/input", inputPath)
	r.Static("/files/output", outputPath)
	r.Static("assets", assetsPath)
	r.Static("css", filepath.Join(templatePath, "css"))
	r.Static("js", filepath.Join(templatePath, "js"))

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	log.Println("服务器启动在 :" + port)
	srv := &http.Server{
		Addr:         fmt.Sprintf(":%s", port),
		Handler:      r,
		ReadTimeout:  15 * time.Minute,
		WriteTimeout: 15 * time.Minute,
		IdleTimeout:  15 * time.Second,
	}

	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Printf("服务器运行出错: %v", err)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	log.Println("接收到关闭信号，正在关闭服务器...")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("服务器关闭失败: %v", err)
	} else {
		log.Println("服务器已成功关闭")
	}
}

// StartServer 启动Web服务器
func StartServer() {
	webServerMain()
}
