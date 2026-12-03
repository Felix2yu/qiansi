package config

import (
	"os"
	"path/filepath"
	"strings"
)

type Config struct {
	Addr     string
	DataDir  string
	DBPath   string
	Uploads  string
	Backups  string
	PublicUI bool
	// Token 非空时，/api 与 /uploads 需要 Bearer 鉴权（默认关闭以保持单机开箱即用）
	Token string
	// CORSOrigins 为允许跨域的来源；空表示只接受同源（浏览器同源请求不带 Origin）
	CORSOrigins []string
	// MCPWrite 是否允许 MCP 写工具（新增直接写，修改/删除需 dry-run 确认）。
	// 默认开启；设置 QIANSI_MCP_WRITE=0 可退回只读模式。
	MCPWrite bool
}

// Resolve 只按环境变量算出各路径，不碰文件系统。
//
// 与 Load 的差别就是「不建目录」这一条：`qiansi backup` 这类导出进程由外部备份工具
// 在应用运行时经 docker exec 调起，库不存在时它必须直接失败，而不是先把 data/
// 建出来、再对着一个空库产出一份「看着合法」的备份。
func Resolve() *Config {
	cfg := &Config{
		Addr:     getenv("QIANSI_ADDR", ":8080"),
		DataDir:  getenv("QIANSI_DATA_DIR", "data"),
		Token:    getenv("QIANSI_TOKEN", ""),
		MCPWrite: getenvBool("QIANSI_MCP_WRITE", true),
	}
	cfg.CORSOrigins = splitList(getenv("QIANSI_CORS_ORIGINS", ""))
	cfg.DBPath = filepath.Join(cfg.DataDir, "qiansi.db")
	cfg.Uploads = filepath.Join(cfg.DataDir, "uploads")
	cfg.Backups = filepath.Join(cfg.DataDir, "backups")
	return cfg
}

// Load 解析配置并保证数据目录存在（服务路径：首次启动即建目录、建库）。
func Load() *Config {
	cfg := Resolve()
	_ = os.MkdirAll(cfg.DataDir, 0o755)
	_ = os.MkdirAll(cfg.Uploads, 0o755)
	_ = os.MkdirAll(cfg.Backups, 0o755)
	return cfg
}

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// getenvBool 解析开关型环境变量：1/true/yes/on 为真，0/false/no/off 为假，
// 空值或无法识别时回落默认值（不让一个拼错的变量悄悄关掉功能）。
func getenvBool(k string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(k))) {
	case "":
		return def
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}

// splitList 解析逗号分隔的白名单；空输入返回 nil（交由 cors 视为不允许跨域）。
func splitList(v string) []string {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
