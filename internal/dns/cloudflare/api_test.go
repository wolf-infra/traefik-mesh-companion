package cloudflare

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// seen is the last request a rawServer received.
type seen struct {
	method, path string
	header       http.Header
	body         []byte
}

// rawServer answers every request with status and body, and records the last request.
func rawServer(t *testing.T, status int, body string) (*Client, *seen) {
	t.Helper()
	last := &seen{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		*last = seen{r.Method, r.URL.EscapedPath(), r.Header.Clone(), b}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return &Client{cfCfg: &Config{Token: testToken}, http: srv.Client(), baseURL: srv.URL + "/"}, last
}

func TestCall(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		wantErr string
	}{
		{"success", 200, `{"success":true,"result":[{"id":"z1","name":"a.com"}],"result_info":{"page":1,"total_pages":1}}`, ""},
		{"HTTP error with Cloudflare messages", 403, `{"success":false,"errors":[{"code":9109,"message":"Invalid access token"}]}`, "HTTP 403: 9109 Invalid access token"},
		{"200 but success=false", 200, `{"success":false,"errors":[{"code":1000,"message":"nope"},{"code":1001,"message":"also"}]}`, "1000 nope; 1001 also"},
		{"not JSON (proxy error page)", 502, `<html>Bad Gateway</html>`, `HTTP 502, unreadable response "<html>Bad Gateway</html>"`},
		{"error without details shows the body", 404, `{}`, `HTTP 404: no error details, body "{}"`},
		{"result of the wrong shape", 200, `{"success":true,"result":"oops"}`, "decoding result"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := rawServer(t, tc.status, tc.body)
			var zones []zone
			_, err := c.call(context.Background(), http.MethodGet, "/zones", nil, nil, &zones)
			if tc.wantErr == "" {
				if err != nil || len(zones) != 1 || zones[0].Name != "a.com" {
					t.Errorf("call() = %v, zones %v", err, zones)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("err = %v, want it to contain %q", err, tc.wantErr)
			}
		})
	}
}

func TestCallRequest(t *testing.T) {
	c, last := rawServer(t, 200, `{"success":true,"result":{}}`)
	r := desired("CNAME", "app.example.com", "tunnel.example.net", "managed-by: tmc")
	if err := c.editRecord(context.Background(), "z/1", "r 1", r); err != nil {
		t.Fatal(err)
	}
	if last.method != http.MethodPatch || last.path != "/zones/z%2F1/dns_records/r%201" {
		t.Errorf("request = %s %s (ids must be escaped, no double slash)", last.method, last.path)
	}
	if last.header.Get("Authorization") != "Bearer "+testToken || last.header.Get("Content-Type") != "application/json" {
		t.Errorf("headers = %v", last.header)
	}
	var sent map[string]any
	_ = json.Unmarshal(last.body, &sent)
	if sent["proxied"] != true || sent["ttl"] != float64(1) || sent["type"] != "CNAME" || sent["comment"] != "managed-by: tmc" || sent["id"] != nil {
		t.Errorf("body = %s", last.body)
	}
}

func TestCallTransportFailures(t *testing.T) {
	t.Run("invalid base URL", func(t *testing.T) {
		c := &Client{cfCfg: &Config{Token: testToken}, http: http.DefaultClient, baseURL: "http://bad\x7f"}
		if _, err := c.listZones(context.Background()); err == nil {
			t.Error("want error")
		}
	})
	t.Run("a token that is not a valid header fails locally", func(t *testing.T) {
		c, _ := rawServer(t, 200, `{"success":true,"result":[]}`)
		c.cfCfg.Token = "bad\ntoken"
		if _, err := c.listZones(context.Background()); err == nil {
			t.Error("want error")
		}
	})
}

func TestListAllStopsOnAnEmptyPage(t *testing.T) {
	// A server that reports more pages than it has must not loop forever.
	c, _ := rawServer(t, 200, `{"success":true,"result":[],"result_info":{"page":1,"total_pages":99}}`)
	zones, err := c.listZones(context.Background())
	if err != nil || len(zones) != 0 {
		t.Errorf("listZones() = %v, %v", zones, err)
	}
}

func TestCallAcceptsADeleteWithoutSuccess(t *testing.T) {
	// Cloudflare's spec: a successful delete returns only {"result":{"id":...}}.
	c, _ := rawServer(t, 200, `{"result":{"id":"r1"}}`)
	if err := c.deleteRecord(context.Background(), "z1", "r1"); err != nil {
		t.Errorf("deleteRecord() = %v", err)
	}
}

// flakyServer fails the first fails requests with status, then succeeds. It counts requests.
func flakyServer(t *testing.T, status, fails int) (*Client, *int) {
	t.Helper()
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		if n <= fails {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10000,"message":"try again"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"result":[]}`))
	}))
	t.Cleanup(srv.Close)
	return &Client{cfCfg: &Config{Token: testToken}, http: srv.Client(), baseURL: srv.URL}, &n
}

func TestCallRetries(t *testing.T) {
	tests := []struct {
		name         string
		method       string
		status       int
		fails        int
		wantErr      bool
		wantRequests int
	}{
		{"5xx then success", http.MethodGet, 502, 2, false, 3},
		{"429 then success", http.MethodGet, 429, 1, false, 2},
		{"gives up after maxAttempts", http.MethodGet, 503, 99, true, maxAttempts},
		{"4xx is not retried", http.MethodGet, 400, 99, true, 1},
		{"POST is retried on 429", http.MethodPost, 429, 1, false, 2},
		{"POST is not retried on 5xx (the record may exist)", http.MethodPost, 502, 99, true, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, n := flakyServer(t, tc.status, tc.fails)
			var body *dnsRecord
			if tc.method == http.MethodPost {
				body = &dnsRecord{}
			}
			_, err := c.call(context.Background(), tc.method, "/x", nil, body, nil)
			if (err != nil) != tc.wantErr || *n != tc.wantRequests {
				t.Errorf("err = %v, requests = %d; want error %v, %d requests", err, *n, tc.wantErr, tc.wantRequests)
			}
		})
	}

	t.Run("a cancelled context stops the wait", func(t *testing.T) {
		c, _ := flakyServer(t, 503, 99)
		c.backoff = time.Hour
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := c.call(ctx, http.MethodGet, "/x", nil, nil, nil); err == nil {
			t.Error("want error")
		}
	})
}
