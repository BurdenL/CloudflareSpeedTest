package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
)

//go:embed static/index.html
var webPage []byte

//go:embed static/app.js
var webScript []byte

//go:embed static/bootstrap.min.css
var bootstrapCSS []byte

//go:embed static/bootstrap.LICENSE
var bootstrapLicense []byte

type webTest struct {
	mu     sync.Mutex
	state  string
	cancel context.CancelFunc
	csv    []byte
	rows   [][]string
}

func serveWeb(listen, executable string, allowedHosts []string) error {
	hosts := make(map[string]bool, len(allowedHosts))
	for _, host := range allowedHosts {
		hosts[strings.ToLower(host)] = true
	}

	test := &webTest{state: "idle"}
	router := chi.NewRouter()
	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !hosts[strings.ToLower(r.Host)] {
				http.Error(w, "访问地址不在允许列表内", http.StatusForbidden)
				return
			}
			if r.Method == http.MethodPost && r.Header.Get("X-CFST-Web") != "1" {
				http.Error(w, "请求来源无效", http.StatusForbidden)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Frame-Options", "DENY")
			next.ServeHTTP(w, r)
		})
	})
	router.Get("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(webPage)
	})
	router.Get("/app.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = w.Write(webScript)
	})
	router.Get("/bootstrap.min.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		_, _ = w.Write(bootstrapCSS)
	})
	router.Get("/bootstrap.LICENSE", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write(bootstrapLicense)
	})
	router.Get("/api/status", func(w http.ResponseWriter, r *http.Request) {
		test.mu.Lock()
		state, rows := test.state, test.rows
		test.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		count := len(rows)
		if count > 100 {
			rows = rows[:100]
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"state": state, "rows": rows, "count": count})
	})
	router.Get("/api/csv", func(w http.ResponseWriter, r *http.Request) {
		test.mu.Lock()
		data := test.csv
		test.mu.Unlock()
		if len(data) == 0 {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename=result.csv")
		_, _ = w.Write(data)
	})
	router.Post("/api/stop", func(w http.ResponseWriter, r *http.Request) {
		test.mu.Lock()
		defer test.mu.Unlock()
		if test.cancel != nil {
			test.state = "stopping"
			test.cancel()
		}
		w.WriteHeader(http.StatusNoContent)
	})
	router.Post("/api/start", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "无法读取测速参数", http.StatusBadRequest)
			return
		}
		args, err := webArgs(r.PostForm)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		test.mu.Lock()
		defer test.mu.Unlock()
		if test.cancel != nil {
			http.Error(w, "已有测速任务正在运行", http.StatusConflict)
			return
		}
		ctx, cancel := context.WithCancel(context.Background())
		test.state, test.cancel, test.csv, test.rows = "running", cancel, nil, nil
		go test.run(ctx, executable, args)
		w.WriteHeader(http.StatusAccepted)
	})
	fmt.Printf("CloudflareSpeedTest Web · %s\n", listen)
	server := http.Server{Addr: listen, Handler: router, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second}
	return server.ListenAndServe()
}

func webArgs(form url.Values) ([]string, error) {
	args := []string{"-p=0"}
	for _, field := range []struct {
		name     string
		min, max float64
		integer  bool
	}{
		{"n", 1, 1000, true}, {"t", 1, 20, true}, {"tp", 1, 65534, true},
		{"dn", 1, 1000, true}, {"dt", 1, 120, true}, {"tl", 0, 9999, true},
		{"tll", 0, 9999, true}, {"tlr", 0, 1, false}, {"sl", 0, 100000, false},
	} {
		raw := form.Get(field.name)
		if raw == "" {
			continue
		}
		number, err := strconv.ParseFloat(raw, 64)
		if field.integer {
			var integer int
			integer, err = strconv.Atoi(raw)
			number = float64(integer)
		}
		if err != nil || math.IsNaN(number) || number < field.min || number > field.max {
			return nil, fmt.Errorf("参数 %s 必须在 %g 到 %g 之间", field.name, field.min, field.max)
		}
		args = append(args, "-"+field.name+"="+raw)
	}
	minDelay, _ := strconv.Atoi(form.Get("tll"))
	maxDelay := 9999
	if value := form.Get("tl"); value != "" {
		maxDelay, _ = strconv.Atoi(value)
	}
	if minDelay > maxDelay {
		return nil, fmt.Errorf("延迟下限不能大于上限")
	}
	if raw := strings.TrimSpace(form.Get("url")); raw != "" {
		target, err := url.ParseRequestURI(raw)
		if err != nil || target.Hostname() == "" || (target.Scheme != "http" && target.Scheme != "https") {
			return nil, fmt.Errorf("请输入有效的 HTTP 或 HTTPS 测速地址")
		}
		args = append(args, "-url="+raw)
	}
	source := form.Get("source")
	switch source {
	case "", "ipv4":
		args = append(args, "-f=ip.txt")
	case "ipv6":
		args = append(args, "-f=ipv6.txt")
	case "custom":
		entries := strings.FieldsFunc(form.Get("ip"), func(r rune) bool {
			return strings.ContainsRune(",， \t\r\n", r)
		})
		if len(entries) == 0 {
			return nil, fmt.Errorf("请输入 IP 地址或 CIDR 网段")
		}
		for _, entry := range entries {
			if ip, err := netip.ParseAddr(entry); err == nil && ip.Zone() == "" && !ip.Is4In6() {
				continue
			}
			prefix, err := netip.ParsePrefix(entry)
			if err != nil || prefix.Addr().Is4In6() || (prefix.Addr().Is4() && prefix.Bits() < 8) {
				return nil, fmt.Errorf("无效的 IP 地址或网段：%s（IPv4 网段最宽支持 /8）", entry)
			}
			if prefix.Addr().Is6() && prefix.Bits() < 32 {
				return nil, fmt.Errorf("IPv6 网段最宽支持 /32：%s", entry)
			}
		}
		args = append(args, "-ip="+strings.Join(entries, ","))
	default:
		return nil, fmt.Errorf("未知 IP 来源")
	}
	if form.Get("mode") == "http" {
		args = append(args, "-httping")
		if raw := form.Get("httping-code"); raw != "" {
			code, err := strconv.Atoi(raw)
			if err != nil || code < 100 || code > 599 {
				return nil, fmt.Errorf("HTTP 状态码必须在 100 到 599 之间")
			}
			args = append(args, "-httping-code="+raw)
		}
		args = append(args, "-cfcolo="+strings.ReplaceAll(form.Get("cfcolo"), " ", ""))
	}
	if form.Get("dd") == "on" {
		args = append(args, "-dd")
	}
	return args, nil
}

func (test *webTest) run(ctx context.Context, executable string, args []string) {
	state := "complete"
	data, rows, err := runWebCommand(ctx, executable, args)
	test.mu.Lock()
	defer test.mu.Unlock()
	if ctx.Err() != nil {
		state = "cancelled"
	} else if err != nil {
		state = "failed"
		fmt.Fprintln(os.Stderr, "Web 测速失败：", err)
	} else {
		test.csv, test.rows = data, rows
	}
	test.cancel()
	test.state, test.cancel = state, nil
}

func runWebCommand(ctx context.Context, executable string, args []string) ([]byte, [][]string, error) {
	dir, err := os.MkdirTemp("", "cfst-web-")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(dir)
	output := filepath.Join(dir, "result.csv")
	cmd := exec.CommandContext(ctx, executable, append(args, "-o="+output)...)
	cmd.Stderr, cmd.Stdout = os.Stderr, os.Stdout
	if err := cmd.Run(); err != nil {
		return nil, nil, err
	}
	data, err := os.ReadFile(output)
	if os.IsNotExist(err) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	rows, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if err != nil || len(rows) == 0 {
		return data, nil, err
	}
	return data, rows[1:], nil
}
