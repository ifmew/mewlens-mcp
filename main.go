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

const version = "0.14.0"

//go:embed tools.json
var catalog json.RawMessage
var known = map[string]bool{}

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
	if time.Since(c.lastOpened) < 10*time.Second {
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
		return map[string]any{"protocolVersion": v, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]string{"name": "xiaozhuaji-mcp", "title": "小爪机", "version": version}, "instructions": "先调用 devices。未连接时由用户在本机窗口完成配对，勿索取配对码。设备 ID 为 phone。键鼠操作结果不确定时先拍照核对，切勿重发。语音先 call 并等待接听，结束用 hangup。"}, nil
	case "ping":
		return struct{}{}, nil
	case "tools/list":
		return catalog, nil
	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments,omitempty"`
		}
		if json.Unmarshal(m.Params, &params) != nil || !known[params.Name] {
			return nil, &fault{-32602, "未知工具或参数无效"}
		}
		p := c.active()
		if p == nil {
			if c.status().Phase == "pending" {
				return toolError("正在配对，请用户在手机核对电脑指纹后允许，再调用 devices。"), nil
			}
			if params.Name == "devices" {
				c.prompt()
			}
			return toolError("小爪机未连接。请用户在本机配对窗口选择局域网或 Tailcat，完成后再调用 devices。请勿将配对码发给智能体。"), nil
		}
		data, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": params})
		result, err := p.rpc(ctx, data)
		if err == nil && params.Name == "live_preview" {
			result, err = c.publish(p, result)
		}
		if err != nil {
			if params.Name == "devices" && ctx.Err() == nil {
				c.disconnect(p, "lost")
				c.prompt()
			}
			return toolError(err.Error() + "。操作结果未知，请先核对，勿自动重发。"), nil
		}
		if c.active() != p {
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
	c.disconnect(nil, "idle")
	running.Wait()
}

func main() {
	headless := flag.Bool("headless", false, "仅在本机标准错误显示配对窗口地址，不自动打开浏览器")
	flag.Parse()
	c, l, err := newConnector()
	if err != nil {
		fmt.Fprintln(os.Stderr, "无法启动本机配对窗口")
		os.Exit(1)
	}
	server := &http.Server{Handler: c, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10, ErrorLog: log.New(io.Discard, "", 0)}
	if *headless {
		c.open = func() {}
		fmt.Fprintln(os.Stderr, c.address())
	}
	go server.Serve(l)
	defer server.Close()
	defer c.disconnect(nil, "idle")
	if f, e := os.Stdin.Stat(); e == nil && f.Mode()&os.ModeCharDevice != 0 {
		fmt.Fprintln(os.Stderr, "小爪机 · 独立连接测试。智能体使用时请将此 EXE 配置为 stdio MCP 服务。按 Ctrl+C 退出。")
		c.prompt()
	}
	c.serve(os.Stdin, os.Stdout)
}
