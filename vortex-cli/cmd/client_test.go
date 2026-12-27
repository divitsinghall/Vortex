package cmd

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestPostJSONSendsTheToken(t *testing.T) {
	tests := []struct {
		name  string
		token string
		want  string
	}{
		{"token set", "my-token", "Bearer my-token"},
		{"token not set", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := "no request"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r.Header.Get("Authorization")
			}))
			defer server.Close()

			t.Setenv("VORTEX_API_TOKEN", tt.token)
			apiURL = server.URL
			resp, err := postJSON("/deploy", []byte("{}"), time.Second)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if got != tt.want {
				t.Fatalf("Authorization is %q, want %q", got, tt.want)
			}
		})
	}
}
