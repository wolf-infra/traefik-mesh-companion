package cloudflare

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// apiURL is Cloudflare's v4 API. Meshpost calls five endpoints, so it talks to them directly instead
// of through an SDK (cloudflare-go v6 doubled the binary). The weekly spec contract test checks
// these calls against Cloudflare's published OpenAPI spec.
const apiURL = "https://api.cloudflare.com/client/v4"

// Largest page sizes the API accepts, so most accounts need a single request per list.
const (
	zonesPerPage   = 50
	recordsPerPage = 5000
)

type zone struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type dnsRecord struct {
	ID      string `json:"id,omitempty"`
	Type    string `json:"type"`
	Name    string `json:"name"`
	Content string `json:"content"`
	Proxied bool   `json:"proxied"`
	TTL     int    `json:"ttl"`
	Comment string `json:"comment"` // "managed-by: <DNS_OWNER>", see ownerPrefix
}

// Requests that hit a network error, a 429 or a 5xx are retried this many times, waiting
// backoff, 2×backoff, … in between, or the server's Retry-After (capped at maxRetryWait).
const (
	maxAttempts  = 3
	maxRetryWait = time.Minute
)

// envelope is the wrapper around every v4 response. Success is a pointer because some
// responses (a DELETE, per the spec) omit it: only an explicit false is a failure.
type envelope struct {
	Success *bool `json:"success"`
	Errors  []struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"errors"`
	Result     json.RawMessage `json:"result"`
	ResultInfo struct {
		Page       int `json:"page"`
		TotalPages int `json:"total_pages"`
	} `json:"result_info"`
}

// call sends one authenticated request, retrying transient failures. A non-nil body is sent as
// JSON, a non-nil out receives the decoded result, and it returns the response's total page count.
func (c *Client) call(ctx context.Context, method, path string, query url.Values, body *dnsRecord, out any) (int, error) {
	var payload []byte
	if body != nil {
		payload, _ = json.Marshal(body) // a dnsRecord always marshals
	}
	u := strings.TrimRight(c.baseURL, "/") + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}

	for attempt := 1; ; attempt++ {
		status, raw, retryAfter, err := c.send(ctx, method, u, payload)
		// A POST is retried only on 429, which Cloudflare sends before processing it: a network
		// error or 5xx may come after the record was created.
		retry := status == http.StatusTooManyRequests ||
			(method != http.MethodPost && (err != nil || status >= 500))
		if !retry || attempt == maxAttempts {
			if err != nil {
				return 0, err
			}
			return decode(method, path, status, raw, out)
		}
		wait := c.backoff << (attempt - 1)
		if retryAfter > 0 {
			wait = min(retryAfter, maxRetryWait)
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(wait):
		}
	}
}

// send makes one attempt and returns the status, the whole body (read to EOF so the
// connection is reused) and the Retry-After delay, if any.
func (c *Client) send(ctx context.Context, method, u string, payload []byte) (int, []byte, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(payload))
	if err != nil {
		return 0, nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+c.cfCfg.Token)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, 0, err
	}
	secs, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
	return resp.StatusCode, raw, time.Duration(secs) * time.Second, nil
}

// decode turns a response into the result or an error that says why it failed.
func decode(method, path string, status int, raw []byte, out any) (int, error) {
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return 0, fmt.Errorf("%s %s: HTTP %d, unreadable response %q: %w", method, path, status, snippet(raw), err)
	}
	if status >= 300 || (env.Success != nil && !*env.Success) {
		msgs := make([]string, 0, len(env.Errors))
		for _, e := range env.Errors {
			msgs = append(msgs, fmt.Sprintf("%d %s", e.Code, e.Message))
		}
		detail := strings.Join(msgs, "; ")
		if detail == "" {
			detail = "no error details, body " + strconv.Quote(snippet(raw))
		}
		return 0, fmt.Errorf("%s %s: HTTP %d: %s", method, path, status, detail)
	}
	if out != nil {
		if err := json.Unmarshal(env.Result, out); err != nil {
			return 0, fmt.Errorf("%s %s: decoding result: %w", method, path, err)
		}
	}
	return env.ResultInfo.TotalPages, nil
}

// snippet keeps error messages short when a proxy answers with a whole HTML page.
func snippet(raw []byte) string {
	const limit = 200
	if len(raw) > limit {
		return string(raw[:limit]) + "…"
	}
	return string(raw)
}

// listAll fetches every page of a list endpoint.
func listAll[T any](ctx context.Context, c *Client, path string, perPage int) ([]T, error) {
	var all []T
	for page := 1; ; page++ {
		var items []T
		q := url.Values{"page": {strconv.Itoa(page)}, "per_page": {strconv.Itoa(perPage)}}
		totalPages, err := c.call(ctx, http.MethodGet, path, q, nil, &items)
		if err != nil {
			return nil, err
		}
		all = append(all, items...)
		if page >= totalPages || len(items) == 0 {
			return all, nil
		}
	}
}

func (c *Client) listZones(ctx context.Context) ([]zone, error) {
	return listAll[zone](ctx, c, "/zones", zonesPerPage)
}

func (c *Client) listRecords(ctx context.Context, zoneID string) ([]dnsRecord, error) {
	return listAll[dnsRecord](ctx, c, "/zones/"+url.PathEscape(zoneID)+"/dns_records", recordsPerPage)
}

func (c *Client) createRecord(ctx context.Context, zoneID string, r dnsRecord) error {
	_, err := c.call(ctx, http.MethodPost, "/zones/"+url.PathEscape(zoneID)+"/dns_records", nil, &r, nil)
	return err
}

func (c *Client) editRecord(ctx context.Context, zoneID, id string, r dnsRecord) error {
	_, err := c.call(ctx, http.MethodPatch, "/zones/"+url.PathEscape(zoneID)+"/dns_records/"+url.PathEscape(id), nil, &r, nil)
	return err
}

func (c *Client) deleteRecord(ctx context.Context, zoneID, id string) error {
	_, err := c.call(ctx, http.MethodDelete, "/zones/"+url.PathEscape(zoneID)+"/dns_records/"+url.PathEscape(id), nil, nil, nil)
	return err
}
