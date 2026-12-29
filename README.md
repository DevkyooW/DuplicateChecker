# DuplicateChecker

轻量、高效、跨平台的重复文件扫描与管理工具（Go 零依赖单文件后端 + 响应式 Web 前端 + 内置 MCP / Agent Skill 支持）。

## 核心特性

- **响应式 Web 界面与主题记忆**：自适应手机、平板与桌面端布局；支持**浅色 / 深色 / 自适应（跟随系统）**三种主题并自动记忆。
- **极致性能与低内存占用**：基于 Go 原生并发与零第三方依赖标准库构建，单二进制体积约 5 MB，内置静态前端资源；采用 `sync.Pool` 复用 256 KiB 缓冲避免 GC 抖动，扫描过程实时流式推送进度（SSE）。
- **两阶段精确去重算法**：
  1. **初筛**：按**扩展名（不区分大小写）+ 文件逻辑体积（非磁盘占用体积）**分组，自动跳过软链接。
  2. **精确校验**：大文件先做首尾采样快速剔除，随后并行流式计算完整 **SHA-256**，哈希完全一致才判定为重复。
- **分组折叠、单文件体积与已解决自动移出**：支持单组折叠、一键全部折叠/展开、按文件名/路径/扩展名筛选，**每个文件独立显示精确大小**；当任一分组只剩下 1 个实体文件（且无受管软链接）即重复已解决时，自动移出当前任务结果列表，不影响磁盘文件及后续任务。
- **回收站保护（默认启用）与二次点击确认**：顶部提供「**优先放入回收站**」开关（默认启用），删除文件或转为软链接时的源文件优先移入系统回收站（macOS 废纸篓 / Windows 回收站 / Linux `gio`/`trash-put`/`kioclient5`）；若当前环境不支持回收站或用户关闭该选项，每次删除都会明确提示**将会永久删除**。
- **软链接自动维护**：支持单个/批量将重复文件替换为软链接，或新建自定义受管软链接；当“建议保留”文件变更或被删除时，自动更新所有受管软链接指向最新的建议保留文件；若该组所有实体文件均被删除，自动移除对应软链接。
- **多任务并行与完整控制**：前端调用**系统原生文件夹选择器**创建任务，支持任务重命名、多任务并行扫描、零 CPU 占用的暂停/继续、停止与手动重新扫描。
- **基于清单的存在性检查**：仅校验清单中记录的文件是否存在且逻辑体积匹配，**不重算哈希**；缺失或大小变化的文件视为不存在并自动排除。
- **任务结果导入、导出与批量备份**：单任务导出为 `<文件夹名>_dupscanresult.json` 单文件；支持批量勾选或一键打包导出 `.zip` 备份；导入支持单选或多选 `.json` / `.zip` 批量还原。
- **网页端服务控制**：支持直接在网页顶部一键**重启服务**或**关闭服务**（关闭后 10 秒倒计时自动关闭本标签页）。
- **内置 MCP Server 与 Agent Skill（免路径硬编码）**：同一程序直接支持 `-mcp`（stdio JSON-RPC 2.0）和 `-init` 自动登记路径，解决每个用户放置程序路径不同的问题。

## 快速启动与关闭（macOS / Windows / Linux）

### macOS
- **启动**：双击 `start-mac.command` 或终端运行 `./DuplicateChecker`
- **关闭**：在网页右上角点击「**关闭服务**」（10 秒后自动关闭标签页），或双击 `stop-mac.command` / 运行 `./DuplicateChecker -stop`
- **解决 macOS 提示“Apple 无法验证...”**：由于未经过付费 Apple Developer ID 公证，首次从外部下载/传输的二进制会带有系统隔离属性（`com.apple.quarantine`）。执行以下任一方式即可永久解除拦截：
  ```bash
  xattr -cr /你的目录/DuplicateChecker
  ```
  或者直接在本机执行 `go build -o DuplicateChecker .` 本地编译（本地编译产物不会触发 Gatekeeper）。

### Windows
- **启动**：双击 `start-windows.bat` 或直接双击 `DuplicateChecker.exe`
- **关闭**：在网页点击「**关闭服务**」，或双击 `stop-windows.bat` / 运行 `DuplicateChecker.exe -stop`

### Linux
- **启动**：运行 `./start-linux.sh` 或 `./DuplicateChecker`
- **关闭**：在网页点击「**关闭服务**」，或运行 `./stop-linux.sh` / `./DuplicateChecker -stop`

程序默认从 `8080` 端口启动（被占用自动顺延），自动打开浏览器并输出本机与局域网访问地址；可用 `./DuplicateChecker -status` 查看运行状态。

## 作为 MCP / Agent Skill 安装

每个用户存放 `DuplicateChecker` 的目录不同，首次使用时在程序所在目录运行一次初始化命令即可自动解决路径问题：

```bash
./DuplicateChecker -init
```

`-init` 会自动完成三件事：
1. 自动识别当前可执行文件的真实绝对路径，登记到系统标准配置目录的 `config.json`（macOS: `~/Library/Application Support/DuplicateChecker/config.json`，Windows: `%AppData%\DuplicateChecker\config.json`，Linux: `~/.config/DuplicateChecker/config.json`）。每次正常启动程序时也会自动刷新该路径，即使移动了程序位置也不会失效。
2. 在同目录生成对应你本机路径的 `mcp-config.json` 并打印可直接粘贴到 Claude Desktop / Cursor / Windsurf / Gemini CLI 的 MCP 配置：
   ```json
   {
     "mcpServers": {
       "duplicate-checker": {
         "command": "/你的实际路径/DuplicateChecker",
         "args": ["-mcp"]
       }
     }
   }
   ```
3. 生成便携版 `SKILL.md`（也可用 `./DuplicateChecker -install-skill ~/.cursor/skills/duplicate-checker` 安装到任意 Agent Skills 目录）。

## 常用命令行参数

- `-port 8080`：首选端口（占用时自动顺延）
- `-host 0.0.0.0`：监听地址（`0.0.0.0` 支持局域网手机/平板访问，`127.0.0.1` 仅本机）
- `-no-open`：启动时不自动打开浏览器
- `-mcp`：以 MCP stdio 服务器模式运行
- `-init`：初始化登记本机路径并生成 MCP 配置与便携 Skill
- `-print-mcp-config`：仅输出当前路径的 MCP JSON 配置
- `-install-skill <目录>`：安装 `SKILL.md` 到指定目录

## 从源码构建

```bash
go test -v -race ./...
go build -trimpath -ldflags="-s -w" -o DuplicateChecker .
# 跨平台批量构建（macOS / Windows / Linux）
bash scripts/build.sh
```
