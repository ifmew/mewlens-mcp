package main

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"sync"
	"time"
)

const version = "0.16.11"

//go:embed tools.json
var catalog json.RawMessage
var known = map[string]bool{}
var captureNames = map[string]bool{
	"capture_file": true, "capture_status": true, "capture_result": true,
	"capture_range": true, "capture_retry": true, "capture_cancel": true,
}

// Only append the complete extension from the paired phone. Keep the nine
// local tool definitions intact even when an old phone is connected.
func captureCatalog(raw json.RawMessage) json.RawMessage {
	type list struct {
		Tools []json.RawMessage `json:"tools"`
	}
	var remote, local list
	if json.Unmarshal(raw, &remote) != nil || json.Unmarshal(catalog, &local) != nil {
		return catalog
	}
	seen := map[string]bool{}
	for _, item := range remote.Tools {
		var tool struct {
			Name        string
			InputSchema struct{ Type string }
		}
		if json.Unmarshal(item, &tool) != nil || !captureNames[tool.Name] {
			continue
		}
		if seen[tool.Name] || tool.InputSchema.Type != "object" {
			return catalog
		}
		seen[tool.Name] = true
		local.Tools = append(local.Tools, item)
	}
	if len(seen) != len(captureNames) {
		return catalog
	}
	out, _ := json.Marshal(local)
	return out
}

func init() {
	var list struct{ Tools []struct{ Name string } }
	if json.Unmarshal(catalog, &list) != nil || len(list.Tools) != 9 {
		panic("invalid tools.json")
	}
	for _, t := range list.Tools {
		known[t.Name] = true
	}
}

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}
type fault struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}
type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *fault          `json:"error,omitempty"`
}

func toolError(text string) any {
	return map[string]any{"isError": true, "content": []any{map[string]string{"type": "text", "text": text}}}
}
func (c *connector) prompt() {
	c.mu.Lock()
	if c.current != nil || time.Since(c.lastOpened) < 10*time.Second {
		c.mu.Unlock()
		return
	}
	c.lastOpened = time.Now()
	c.mu.Unlock()
	c.open()
}

func (c *connector) handle(ctx context.Context, m message) (any, *fault) {
	switch m.Method {
	case "initialize":
		var params struct{ ProtocolVersion string }
		json.Unmarshal(m.Params, &params)
		v := params.ProtocolVersion
		switch v {
		case "2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05":
		default:
			v = "2025-11-25"
		}
		instructions := "首次配对时将手机帮助中的 connection 传给 devices，勿回显或记录。断网、手机重开 MCP 或 EXE 重启后自动重连，直接调用 devices({})。手机已移除连接时停止重试。设备 ID 为 phone。操作前先看图核对焦点和输入法，结果不明时勿重发。"
		if c.capture {
			instructions += " Tailcat 连接后刷新 tools/list。若有 capture_file，先用 take_photo 核对文件，再开始采集。用 capture_status 查进度，结束后直接用 capture_range 取图，核对来源才需要 capture_result。"
		}
		return map[string]any{"protocolVersion": v, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]string{"name": "xiaozhuaji-mcp", "title": "MewLens MCP", "version": version}, "instructions": instructions}, nil
	case "ping":
		return struct{}{}, nil
	case "tools/list":
		if c.capture {
			c.waitRestored(ctx)
		}
		if p := c.active(); c.capture && p != nil && p.mode == "tailcat" {
			raw, err := p.rpc(ctx, []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
			if err == nil {
				list := captureCatalog(raw)
				c.mu.Lock()
				if c.current == p {
					c.toolset = list
				}
				c.mu.Unlock()
			} else if ctx.Err() == nil {
				c.peerFailure(p, err)
			}
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.toolset != nil {
			return c.toolset, nil
		}
		return catalog, nil
	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments,omitempty"`
		}
		if json.Unmarshal(m.Params, &params) != nil {
			return nil, &fault{-32602, "未知工具或参数无效"}
		}
		if params.Name == "devices" && (len(params.Arguments) == 0 || string(params.Arguments) == "{}") {
			c.waitRestored(ctx)
		}
		p := c.active()
		if params.Name == "devices" && len(params.Arguments) > 0 {
			var args map[string]json.RawMessage
			if json.Unmarshal(params.Arguments, &args) != nil {
				return toolError("设备查询参数无效"), nil
			}
			if len(args) > 0 {
				var link string
				if len(args) != 1 || json.Unmarshal(args["connection"], &link) != nil || link == "" {
					return toolError("首次连接只需传 connection"), nil
				}
				var err error
				p, err = c.joinAgent(ctx, link)
				if err != nil {
					return toolError(err.Error()), nil
				}
				// This field belongs to the local connector only.
				params.Arguments = json.RawMessage("{}")
			}
		}
		if p == nil && (known[params.Name] || c.capture && captureNames[params.Name]) {
			switch c.status().Phase {
			case "suspended":
				return toolError(errSuspended.Error()), nil
			case "removed":
				return toolError(errRemoved.Error()), nil
			case "remove_failed":
				return toolError("手机已移除连接，本次已停止重试。本机记录清理失败，请检查用户目录。"), nil
			case "reconnecting", "restoring":
				return toolError("Tailcat 正在自动重连，本次请求未发送。稍后用无参数 devices 查询。"), nil
			case "busy":
				return toolError(errBusy.Error()), nil
			}
		}
		if !known[params.Name] && !(c.capture && p != nil && p.mode == "tailcat" && captureNames[params.Name]) {
			return nil, &fault{-32602, "未知工具或参数无效"}
		}
		if p == nil {
			if c.status().Phase == "pending" {
				return toolError("正在连接，请稍后用无参数 devices 查询。"), nil
			}
			if params.Name == "devices" {
				c.prompt()
			}
			return toolError("小爪机未连接。请用手机帮助中复制的 connection 调用 devices。"), nil
		}
		data, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": params})
		result, err := p.rpc(ctx, data)
		if err == nil && params.Name == "live_preview" {
			result, err = c.publish(p, result)
		}
		if err != nil {
			if err == errSuspended || err == errRemoved {
				c.peerFailure(p, err)
				return toolError(err.Error()), nil
			}
			if p.mode == "tailcat" && err == errConnection && ctx.Err() == nil {
				c.recoverPeer(p)
				return toolError("Tailcat 正在自动重连。操作结果未知，请先核对，勿自动重发。"), nil
			}
			if p.mode != "tailcat" && params.Name == "devices" && ctx.Err() == nil {
				c.disconnect(p, "lost")
				c.prompt()
			}
			return toolError(err.Error() + "。操作结果未知，请先核对，勿自动重发。"), nil
		}
		c.mu.Lock()
		same := c.current == p
		c.mu.Unlock()
		if !same {
			return toolError("连接已结束。"), nil
		}
		return result, nil
	default:
		return nil, &fault{-32601, "Method not found"}
	}
}

// A blocked camera or voice call must not block hangup or cancellation.
// Only explicit requests from stdin can cause a tool call. No request logging.
func (c *connector) serve(in io.Reader, out io.Writer) {
	input := bufio.NewScanner(in)
	input.Buffer(make([]byte, 64<<10), 2<<20)
	var mu sync.Mutex
	jobs := map[string]context.CancelFunc{}
	var running sync.WaitGroup
	send := func(id json.RawMessage, v any, f *fault) { json.NewEncoder(out).Encode(response{"2.0", id, v, f}) }
	for input.Scan() {
		var m message
		if json.Unmarshal(input.Bytes(), &m) != nil {
			mu.Lock()
			send(nil, nil, &fault{-32700, "Parse error"})
			mu.Unlock()
			continue
		}
		if len(m.ID) == 0 {
			if m.Method == "notifications/cancelled" {
				var p struct{ RequestID json.RawMessage }
				json.Unmarshal(m.Params, &p)
				mu.Lock()
				if cancel := jobs[string(p.RequestID)]; cancel != nil {
					cancel()
				}
				mu.Unlock()
			}
			continue
		}
		id := string(m.ID)
		mu.Lock()
		if m.JSONRPC != "2.0" || m.Method == "" || jobs[id] != nil || len(jobs) >= 12 {
			send(m.ID, nil, &fault{-32600, "Invalid or busy request"})
			mu.Unlock()
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		jobs[id] = cancel
		mu.Unlock()
		running.Go(func() {
			defer cancel()
			result, err := c.handle(ctx, m)
			mu.Lock()
			defer mu.Unlock()
			delete(jobs, id)
			if ctx.Err() == nil {
				send(m.ID, result, err)
			}
		})
	}
	c.mu.Lock()
	c.stopping = true
	c.mu.Unlock()
	c.disconnect(nil, "idle")
	running.Wait()
}

func main() {
	flag.Bool("developer", false, "兼容旧开发机脚本，Tailcat 默认不限时")
	capture := flag.Bool("capture", false, "在 Tailcat 配对完成后，向支持采集的手机发现单文件采集工具")
	headless := flag.Bool("headless", false, "仅在本机标准错误显示配对窗口地址，不自动打开浏览器")
	flag.Parse()
	c, l, err := newConnector()
	if err != nil {
		fmt.Fprintln(os.Stderr, "无法启动本机配对窗口")
		os.Exit(1)
	}
	server := &http.Server{Handler: c, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10, ErrorLog: log.New(io.Discard, "", 0)}
	c.capture = *capture
	c.store = localProfile()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	c.resumeOnStart(ctx)
	if *headless {
		c.open = func() {}
		fmt.Fprintln(os.Stderr, c.address())
	}
	go server.Serve(l)
	defer server.Close()
	defer c.disconnect(nil, "idle")
	if f, e := os.Stdin.Stat(); e == nil && f.Mode()&os.ModeCharDevice != 0 {
		fmt.Fprintln(os.Stderr, "MewLens MCP · 独立连接测试。智能体使用时请将此 EXE 配置为 stdio MCP 服务。按 Ctrl+C 退出。")
		if c.status().Phase == "idle" {
			c.prompt()
		}
	}
	c.serve(os.Stdin, os.Stdout)
}
