package main

import (
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

func main() {
	binary := "cfst"
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	listen := flag.String("listen", "127.0.0.1:8080", "Web 监听地址")
	host := flag.String("host", "", "允许访问的浏览器主机名和端口")
	speedtest := flag.String("speedtest", binary, "测速命令的文件路径")
	flag.Parse()

	_, port, err := net.SplitHostPort(*listen)
	if err != nil || port == "" {
		fail(fmt.Errorf("无效的监听地址：%s", *listen))
	}
	allowedHosts := []string{net.JoinHostPort("127.0.0.1", port), net.JoinHostPort("localhost", port)}
	if *host != "" {
		allowedHosts = append(allowedHosts, *host)
	}
	executable, err := filepath.Abs(*speedtest)
	if err != nil {
		fail(err)
	}
	if _, err := exec.LookPath(executable); err != nil {
		fail(fmt.Errorf("无法执行测速命令 %s：%w", executable, err))
	}
	if err := serveWeb(*listen, executable, allowedHosts); err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
