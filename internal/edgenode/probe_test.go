package edgenode

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestWebPagesAreFoundWithoutSeeingPrograms(t *testing.T) {
	port := func(answer http.HandlerFunc) int {
		server := httptest.NewServer(answer)
		t.Cleanup(server.Close)
		return server.Listener.Addr().(*net.TCPAddr).Port
	}
	page := port(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
	proxy := port(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusBadRequest)
	})
	system := port(func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("Server", "AirTunes/900.1") })
	other, err := net.Listen("tcp", "127.0.0.1:0") // a database, say
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	go func() {
		for {
			connection, err := other.Accept()
			if err != nil {
				return
			}
			_, _ = connection.Write([]byte("J\x00\x00\x00\n8.0"))
			_ = connection.Close()
		}
	}()
	want := map[int]Service{page: {Port: page, Program: "web"}, proxy: {Port: proxy, Program: "web", Sensitive: riskyPrograms[0].risk}}
	got := map[int]Service{}
	for _, service := range webPages(context.Background(), []int{page, proxy, system, other.Addr().(*net.TCPAddr).Port, 1}) {
		got[service.Port] = service
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
}
