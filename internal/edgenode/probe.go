package edgenode

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const probeTimeout = time.Second

// usualPorts are those that tools for making web pages and local web apps use
// unless told otherwise.
func usualPorts() []int {
	ports := []int{80, 1234, 1313, 4000, 4173, 4200, 4321, 5000, 5500, 6006, 7860, 8188, 8787, 8888, 9000, 9090, 11434}
	for _, group := range [][2]int{{3000, 3010}, {5173, 5180}, {8000, 8010}, {8080, 8090}} {
		for port := group[0]; port <= group[1]; port++ {
			ports = append(ports, port)
		}
	}
	return ports
}

// webPages finds which of these ports of this computer answer like a web server.
func webPages(ctx context.Context, ports []int) []Service {
	found := make([]Service, len(ports))
	var wait sync.WaitGroup
	for i, port := range ports {
		wait.Add(1)
		go func() {
			defer wait.Done()
			found[i] = webPage(ctx, port)
		}()
	}
	wait.Wait()
	found = slices.DeleteFunc(found, func(s Service) bool { return s.Port == 0 })
	slices.SortFunc(found, func(a, b Service) int { return a.Port - b.Port })
	return found
}

func webPage(ctx context.Context, port int) Service {
	answer := askPort(ctx, port, "GET / HTTP/1.1\r\nHost: 127.0.0.1:"+strconv.Itoa(port)+"\r\nAccept: text/html\r\nConnection: close\r\n\r\n")
	// AirPlay belongs to the system.
	if answer == nil || strings.HasPrefix(answer.Header.Get("Server"), "AirTunes") {
		return Service{}
	}
	service := Service{Port: port, Program: "web", Sensitive: SensitiveService(net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))}
	// Without a program name, only its behaviour gives a proxy away: it tries to
	// reach a name that cannot exist, where a web server refuses the method.
	proxy := askPort(ctx, port, "CONNECT pillars.invalid:443 HTTP/1.1\r\nHost: pillars.invalid:443\r\n\r\n")
	if proxy != nil && slices.Contains([]int{http.StatusOK, http.StatusProxyAuthRequired, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout}, proxy.StatusCode) {
		service.Sensitive = riskyPrograms[0].risk
	}
	return service
}

// askPort returns the head of the answer, or nil if it is not HTTP.
func askPort(ctx context.Context, port int, request string) *http.Response {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	connection, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return nil
	}
	defer connection.Close()
	_ = connection.SetDeadline(time.Now().Add(probeTimeout))
	if _, err = io.WriteString(connection, request); err != nil {
		return nil
	}
	response, err := http.ReadResponse(bufio.NewReader(io.LimitReader(connection, 64<<10)), nil)
	if err != nil {
		return nil
	}
	_ = response.Body.Close()
	return response
}
