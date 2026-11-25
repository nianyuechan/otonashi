// Package observability 提供默认关闭的回环 pprof 与 goroutine 快照端点。
// 仅当显式传入非空回环地址（127.0.0.0/8 或 ::1，或解析到回环的 localhost）时才监听；
// 通配地址（0.0.0.0、::、空主机名）及非回环地址一律拒绝，防止剖析端点暴露到本机之外。
package observability

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/pprof"
	"runtime"
	"sync"
	"time"
)

// ResolveLoopbackAddr 解析并校验 TCP 地址必须落在 loopback（127.0.0.0/8 或 ::1）。
func ResolveLoopbackAddr(addr string) (*net.TCPAddr, error) {
	if addr == "" {
		return nil, fmt.Errorf("pprof address is empty")
	}
	tcpAddr, err := net.ResolveTCPAddr("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("resolve %q: %w", addr, err)
	}
	if tcpAddr.IP == nil || !tcpAddr.IP.IsLoopback() {
		return nil, fmt.Errorf("address %q must resolve to loopback (127.0.0.0/8 or ::1), got %s", addr, tcpAddr)
	}
	return tcpAddr, nil
}

// StartPprof 在回环地址上启动 pprof HTTP 服务（若 addr 为空则不启动并返回空操作）。
// 返回实际绑定地址（支持 127.0.0.1:0 动态端口）以及幂等的 stop 函数。
func StartPprof(addr string) (boundAddr string, stop func(), err error) {
	if addr == "" {
		return "", func() {}, nil
	}
	tcpAddr, err := ResolveLoopbackAddr(addr)
	if err != nil {
		return "", func() {}, err
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)

	runtime.SetBlockProfileRate(10_000)
	runtime.SetMutexProfileFraction(100)

	listener, err := net.ListenTCP("tcp", tcpAddr)
	if err != nil {
		runtime.SetBlockProfileRate(0)
		runtime.SetMutexProfileFraction(0)
		return "", func() {}, fmt.Errorf("pprof listen %s: %w", addr, err)
	}
	server := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() { _ = server.Serve(listener) }()

	var once sync.Once
	stopFn := func() {
		once.Do(func() {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = server.Shutdown(shutdownCtx)
			_ = listener.Close()
			runtime.SetBlockProfileRate(0)
			runtime.SetMutexProfileFraction(0)
		})
	}
	return listener.Addr().String(), stopFn, nil
}
