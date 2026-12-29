package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/DevkyooW/DuplicateChecker/internal/manager"
	"github.com/DevkyooW/DuplicateChecker/internal/mcp"
	"github.com/DevkyooW/DuplicateChecker/internal/platform"
	"github.com/DevkyooW/DuplicateChecker/internal/server"
	"github.com/DevkyooW/DuplicateChecker/internal/setup"
	"github.com/DevkyooW/DuplicateChecker/internal/store"
)

const appVersion = "1.1.0"

type runtimeState struct {
	PID       int    `json:"pid"`
	Port      int    `json:"port"`
	LocalURL  string `json:"localUrl"`
	StartedAt string `json:"startedAt"`
}

func runtimeStatePath() string {
	return filepath.Join(store.DefaultConfigDir(), "runtime.json")
}

func writeRuntimeState(port int, localURL string) {
	dir := store.DefaultConfigDir()
	_ = os.MkdirAll(dir, 0o755)
	st := runtimeState{
		PID:       os.Getpid(),
		Port:      port,
		LocalURL:  localURL,
		StartedAt: time.Now().Format(time.RFC3339),
	}
	if b, err := json.MarshalIndent(st, "", "  "); err == nil {
		_ = os.WriteFile(runtimeStatePath(), b, 0o644)
	}
}

func removeRuntimeStateIfMine() {
	raw, err := os.ReadFile(runtimeStatePath())
	if err != nil {
		return
	}
	var st runtimeState
	if json.Unmarshal(raw, &st) == nil && st.PID == os.Getpid() {
		_ = os.Remove(runtimeStatePath())
	}
}

func readRuntimeState() (*runtimeState, error) {
	raw, err := os.ReadFile(runtimeStatePath())
	if err != nil {
		return nil, err
	}
	var st runtimeState
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

func stopRunningInstance() error {
	st, err := readRuntimeState()
	if err != nil {
		return fmt.Errorf("未检测到正在运行的 DuplicateChecker 服务")
	}

	// 1. Prefer graceful HTTP shutdown so manifests flush cleanly.
	client := &http.Client{Timeout: 2 * time.Second}
	resp, httpErr := client.Post(st.LocalURL+"/api/system/shutdown", "application/json", nil)
	if httpErr == nil {
		_ = resp.Body.Close()
		fmt.Printf("已向运行中的服务 (%s, PID %d) 发送优雅关闭指令。\n", st.LocalURL, st.PID)
		return nil
	}

	// 2. Fallback: terminate recorded PID directly.
	if st.PID > 0 {
		if proc, findErr := os.FindProcess(st.PID); findErr == nil {
			_ = proc.Signal(os.Interrupt)
			time.Sleep(300 * time.Millisecond)
			_ = proc.Kill()
		}
	}
	_ = os.Remove(runtimeStatePath())
	fmt.Printf("已清理服务进程 (PID %d)。\n", st.PID)
	return nil
}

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

	stopMode := flag.Bool("stop", false, "停止正在运行的 DuplicateChecker 后台服务")
	statusMode := flag.Bool("status", false, "查看当前服务运行状态")
	mcpMode := flag.Bool("mcp", false, "以 MCP (Model Context Protocol) stdio 模式运行，供 AI Agent 调用")
	initMode := flag.Bool("init", false, "初始化登记当前程序路径，并生成 MCP 配置与便携 Skill")
	printMCP := flag.Bool("print-mcp-config", false, "仅输出当前程序路径对应的 MCP JSON 配置片段")
	installSkillDir := flag.String("install-skill", "", "将便携 Agent Skill (SKILL.md) 安装到指定目录")
	flag.Parse()

	if *stopMode {
		if err := stopRunningInstance(); err != nil {
			fmt.Println(err.Error())
		}
		return
	}

	if *statusMode {
		st, err := readRuntimeState()
		if err != nil {
			fmt.Println("状态: 未运行")
			return
		}
		client := &http.Client{Timeout: 1 * time.Second}
		resp, err := client.Get(st.LocalURL + "/api/info")
		if err == nil {
			_ = resp.Body.Close()
			fmt.Printf("状态: 运行中\n地址: %s\nPID:  %d\n启动: %s\n", st.LocalURL, st.PID, st.StartedAt)
		} else {
			fmt.Println("状态: 未运行（存在过期状态文件）")
			_ = os.Remove(runtimeStatePath())
		}
		return
	}

	if *printMCP {
		binPath, err := setup.ResolveExecutablePath()
		if err != nil {
			log.Fatalf("解析当前程序路径失败: %v", err)
		}
		snippet, err := setup.MCPConfigJSON(binPath)
		if err != nil {
			log.Fatalf("生成 MCP 配置失败: %v", err)
		}
		fmt.Println(snippet)
		return
	}

	if *installSkillDir != "" {
		binPath, _ := setup.ResolveExecutablePath()
		outPath, err := setup.InstallSkill(*installSkillDir, binPath)
		if err != nil {
			log.Fatalf("安装 Skill 失败: %v", err)
		}
		fmt.Printf("已安装 Skill 至: %s\n", outPath)
		return
	}

	if *initMode {
		cfg, snippet, err := setup.Init(appVersion, *dataPath)
		if err != nil {
			log.Fatalf("初始化配置失败: %v", err)
		}
		skillPath, _ := setup.InstallSkill("", cfg.BinaryPath)
		fmt.Printf("==============================================\n")
		fmt.Printf("  DuplicateChecker v%s 初始化完成\n", appVersion)
		fmt.Printf("  已登记程序路径: %s\n", cfg.BinaryPath)
		fmt.Printf("  配置目录:       %s\n", store.DefaultConfigDir())
		if skillPath != "" {
			fmt.Printf("  便携 Skill:     %s\n", skillPath)
		}
		fmt.Printf("==============================================\n")
		fmt.Printf("\n可将以下 MCP 配置复制到 Claude Desktop / Cursor / Windsurf / Gemini CLI：\n\n%s\n", snippet)
		return
	}

	// Silently keep binary path registry up-to-date whenever user launches from a new location.
	_, _, _ = setup.Init(appVersion, *dataPath)

	st, err := store.New(*dataPath)
	if err != nil {
		log.Fatalf("初始化数据存储失败: %v", err)
	}

	mgr, err := manager.New(st)
	if err != nil {
		log.Fatalf("加载任务清单失败: %v", err)
	}

	// MCP stdio mode: keep stdout strictly reserved for JSON-RPC 2.0 messages.
	if *mcpMode {
		defer mgr.Shutdown()
		mcpSrv := mcp.New(mgr, appVersion)
		if err := mcpSrv.RunStdio(); err != nil {
			log.Fatalf("MCP 服务退出: %v", err)
		}
		return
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

	writeRuntimeState(actualPort, localURL)
	defer removeRuntimeStateIfMine()

	var httpServer *http.Server
	var restartRequested int32
	var stopOnce sync.Once

	triggerStop := func(restart bool) {
		stopOnce.Do(func() {
			if restart {
				atomic.StoreInt32(&restartRequested, 1)
				fmt.Println("\n收到重启指令，正在保存清单并重启服务...")
			} else {
				fmt.Println("\n收到关闭指令，正在保存任务清单并退出...")
			}
			if httpServer != nil {
				ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
				defer cancel()
				_ = httpServer.Shutdown(ctx)
				// Force-close lingering SSE connections so shutdown/restart returns promptly.
				_ = httpServer.Close()
			}
		})
	}

	shutdownFn := func() { triggerStop(false) }
	restartFn := func() { triggerStop(true) }

	srv := server.New(mgr, server.ServerInfo{
		Version:  appVersion,
		Port:     actualPort,
		LocalURL: localURL,
		LanURLs:  lanURLs,
	}, restartFn, shutdownFn)

	httpServer = &http.Server{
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
	fmt.Printf("  停止服务: ./DuplicateChecker -stop 或在网页点击「关闭服务」\n")
	fmt.Printf("==============================================\n")

	if !*noOpen {
		go func() {
			time.Sleep(250 * time.Millisecond)
			_ = platform.OpenBrowser(localURL)
		}()
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		shutdownFn()
	}()

	if err := httpServer.Serve(ln); err != nil && err != http.ErrServerClosed {
		log.Fatalf("服务异常退出: %v", err)
	}

	// Perform cleanup deterministically in main() after Serve returns,
	// so the process never exits prematurely before RestartSelf executes.
	mgr.Shutdown()
	removeRuntimeStateIfMine()
	_ = ln.Close()

	if atomic.LoadInt32(&restartRequested) == 1 {
		exe, err := setup.ResolveExecutablePath()
		if err != nil {
			exe = os.Args[0]
		}
		args := []string{
			"-host", *host,
			"-port", strconv.Itoa(actualPort),
			"-data", *dataPath,
			"-no-open",
		}
		if err := platform.RestartSelf(exe, args); err != nil {
			log.Fatalf("重启服务失败: %v", err)
		}
	}
}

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
