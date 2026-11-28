package pluginkit

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNewHTTPClientBoundsRedirects(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/ok" {
			writer.WriteHeader(http.StatusOK)
			return
		}
		http.Redirect(writer, request, "/next", http.StatusFound)
	}))
	defer server.Close()

	client := NewHTTPClient(2)
	request, err := http.NewRequest(http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Do(request)
	if err == nil {
		response.Body.Close()
		t.Fatal("redirect loop did not stop")
	}

	zero := NewHTTPClient(0)
	request, err = http.NewRequest(http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err = zero.Do(request)
	if err == nil {
		response.Body.Close()
		t.Fatal("zero redirect limit followed a redirect")
	}
}

func TestHTTPClientReturnsSharedInstance(t *testing.T) {
	if HTTPClient() == nil || HTTPClient() != HTTPClient() {
		t.Fatal("HTTPClient is not a stable shared client")
	}
}
