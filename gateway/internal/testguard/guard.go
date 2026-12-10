// Package testguard 把测试进程的默认 HTTP 传输限制在回环地址。
package testguard

import (
	"net"
	"net/http"
	"strings"
)

func init() {
	http.DefaultTransport = loopbackOnlyTransport{base: http.DefaultTransport}
}

type loopbackOnlyTransport struct {
	base http.RoundTripper
}

func (t loopbackOnlyTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	host := request.URL.Hostname()
	address := net.ParseIP(host)
	if strings.EqualFold(host, "localhost") || address != nil && address.IsLoopback() {
		return t.base.RoundTrip(request)
	}
	panic("test attempted external HTTP request to " + request.URL.Host)
}
