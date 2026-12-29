package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/DevkyooW/DuplicateChecker/internal/manager"
	"github.com/DevkyooW/DuplicateChecker/internal/platform"
	"github.com/DevkyooW/DuplicateChecker/internal/server"
	"github.com/DevkyooW/DuplicateChecker/internal/store"
)

const appVersion = "1.0.0"

func main() {
	defaultPort := 8080
	if envPort := os.Getenv("PORT"); envPort != "" {
		if p, err := strconv.Atoi(envPort); err == nil && p >= 0 && p <= 65535 {
			defaultPort = p
		}
	}

	host := flag.String("host", "0.0.0.0", "监听地址（0.0.0.0 支持局域网手机/平板访问，127.0.0.1 仅本机）")
	port := flag.Int("port", defaultPort, "首选端口（被占用时自动顺延自适应）")
	dataPath := flag.String("data", store.DefaultDataPath(), "任务与清单持久化 JSON 路径")
	noOpen := flag.Bool("no-open", false, "启动后不自动打开浏览器")
	flag.Parse()

	st, err := store.New(*dataPath)
	if err != nil {
		log.Fatalf("初始化数据存储失败: %v", err)
	}

	mgr, err := manager.New(st)
	if err != nil {
		log.Fatalf("加载任务清单失败: %v", err)
	}

	ln, actualPort, err := listenAdaptive(*host, *port)
	if err != nil {
		log.Fatalf("监听端口失败: %v", err)
	}

	localURL := fmt.Sprintf("http://127.0.0.1:%d", actualPort)
	var lanURLs []string
	if *host == "0.0.0.0" || *host == "" || *host == "::" {
		for _, ip := range platform.GetLocalIPs() {
			lanURLs = append(lanURLs, fmt.Sprintf("http://%s:%d", ip, actualPort))
		}
	}

	srv := server.New(mgr, server.ServerInfo{
		Version:  appVersion,
		Port:     actualPort,
		LocalURL: localURL,
		LanURLs:  lanURLs,
	})

	httpServer := &http.Server{
		Handler:           srv,
		ReadHeaderTimeout: 10 * time.Second,
	}

	fmt.Printf("==============================================\n")
	fmt.Printf("  DuplicateChecker v%s 已启动\n", appVersion)
	fmt.Printf("  本机访问: %s\n", localURL)
	for _, u := range lanURLs {
		fmt.Printf("  局域网访问: %s\n", u)
	}
	fmt.Printf("  清单存储: %s\n", *dataPath)
	fmt.Printf("==============================================\n")

	if !*noOpen {
		go func() {
			time.Sleep(250 * time.Millisecond)
			_ = platform.OpenBrowser(localURL)
		}()
	}

	// Graceful shutdown on Ctrl+C / SIGTERM.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		fmt.Println("\n正在保存任务清单并退出...")
		mgr.Shutdown()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(ctx)
	}()

	if err := httpServer.Serve(ln); err != nil && err != http.ErrServerClosed {
		log.Fatalf("服务异常退出: %v", err)
	}
}

// listenAdaptive binds to preferredPort, probing up to +100 ports if occupied,
// and finally falling back to an OS-assigned ephemeral port (:0).
func listenAdaptive(host string, preferredPort int) (net.Listener, int, error) {
	if preferredPort > 0 {
		maxPort := preferredPort + 100
		if maxPort > 65535 {
			maxPort = 65535
		}
		for p := preferredPort; p <= maxPort; p++ {
			addr := net.JoinHostPort(host, strconv.Itoa(p))
			ln, err := net.Listen("tcp", addr)
			if err == nil {
				return ln, ln.Addr().(*net.TCPAddr).Port, nil
			}
		}
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		return nil, 0, err
	}
	return ln, ln.Addr().(*net.TCPAddr).Port, nil
}
