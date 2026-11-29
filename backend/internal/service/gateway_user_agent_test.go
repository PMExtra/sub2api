package service

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestForwardUserAgentOnWire(t *testing.T) {
	for _, protocol := range []string{"HTTP/1.1", "HTTP/2.0"} {
		t.Run(protocol, func(t *testing.T) {
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Received-Protocol", r.Proto)
				for _, userAgent := range r.Header.Values("User-Agent") {
					w.Header().Add("X-Received-User-Agent", userAgent)
				}
			}))
			server.EnableHTTP2 = protocol == "HTTP/2.0"
			server.StartTLS()
			defer server.Close()

			cases := []struct {
				name     string
				inbound  string
				explicit string
				want     []string
			}{
				{name: "client value", inbound: "client/1.0", want: []string{"client/1.0"}},
				{name: "client omitted header"},
				{name: "explicit upstream value", inbound: "client/1.0", explicit: "provider/2.0", want: []string{"provider/2.0"}},
			}
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					c, _ := gin.CreateTestContext(httptest.NewRecorder())
					c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
					if tc.inbound != "" {
						c.Request.Header.Set("User-Agent", tc.inbound)
					}
					req, err := http.NewRequest(http.MethodGet, server.URL, nil)
					require.NoError(t, err)
					if tc.explicit != "" {
						req.Header.Set("User-Agent", tc.explicit)
					}
					forwardUserAgent(req.Header, c)

					resp, err := server.Client().Do(req)
					require.NoError(t, err)
					defer func() { require.NoError(t, resp.Body.Close()) }()
					require.Equal(t, protocol, resp.Header.Get("X-Received-Protocol"))
					require.Equal(t, tc.want, resp.Header.Values("X-Received-User-Agent"))
				})
			}
		})
	}
}
