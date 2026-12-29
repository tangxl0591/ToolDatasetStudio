// ToolDatasetStudio 服务入口：本地单二进制服务，
// 同时提供 /api/v1 接口与嵌入的 Vue 前端页面。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	"tooldatasetstudio/internal/api"
	"tooldatasetstudio/internal/config"
	"tooldatasetstudio/internal/storage"
)

func main() {
	configPath := flag.String("config", "", "配置文件路径（默认自动查找程序旁或当前目录的 config.yaml）")
	flag.Parse()

	cfg, err := config.Load(*configPath)
	if err != nil {
		log.Fatalf("加载配置失败: %v", err)
	}
	log.Printf("配置来源: %s", cfg.Source)
	log.Printf("数据目录: %s", cfg.DataDirAbs())
	log.Printf("导出目录: %s", cfg.ExportsDirAbs())
	log.Printf("单次生成上限: %d 条（config.yaml 的 generation.max_target）", cfg.Generation.MaxTarget)

	db, err := storage.Open(cfg)
	if err != nil {
		log.Fatalf("初始化数据库失败: %v", err)
	}

	if os.Getenv("TDS_DEBUG") != "1" {
		gin.SetMode(gin.ReleaseMode)
	}
	srv := &http.Server{
		Addr:              cfg.Addr(),
		Handler:           api.NewRouter(db, cfg.ExportsDirAbs(), cfg.Generation.MaxTarget),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("ToolDatasetStudio 监听地址: %s", cfg.Addr())
		for _, url := range accessURLs(cfg.Server.Host, cfg.Server.Port) {
			log.Printf("访问地址: %s", url)
		}
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("服务启动失败: %v", err)
		}
	}()

	// 优雅关闭：收到 SIGINT/SIGTERM 后停止接收新请求，
	// 等待进行中的请求完成，再关闭数据库。
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	log.Println("收到退出信号，正在关闭服务…")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("HTTP 服务关闭超时: %v", err)
	}
	if err := storage.Close(db); err != nil {
		log.Printf("关闭数据库失败: %v", err)
	}
	log.Println("已安全退出")
}

// accessURLs 返回可访问的 URL 列表。监听 0.0.0.0/:: 时枚举本机
// 非回环 IPv4 地址，方便同网段设备直接照日志里的地址访问。
func accessURLs(host string, port int) []string {
	if host != "0.0.0.0" && host != "::" && host != "" {
		return []string{fmt.Sprintf("http://%s", net.JoinHostPort(host, fmt.Sprint(port)))}
	}
	urls := []string{fmt.Sprintf("http://127.0.0.1:%d", port)}
	ifaces, err := net.Interfaces()
	if err != nil {
		return urls
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipNet.IP.To4()
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
				continue
			}
			urls = append(urls, fmt.Sprintf("http://%s:%d", ip.String(), port))
		}
	}
	return urls
}
