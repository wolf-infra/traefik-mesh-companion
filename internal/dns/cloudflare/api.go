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
)

// apiURL is Cloudflare's v4 API. TMC calls five endpoints, so it talks to them directly instead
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
}

// envelope is the wrapper around every v4 response.
type envelope struct {
	Success bool `json:"success"`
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

// call sends one authenticated request. A non-nil body is sent as JSON, a non-nil out receives
// the decoded result, and it returns the response's total page count.
func (c *Client) call(ctx context.Context, method, path string, query url.Values, body *dnsRecord, out any) (int, error) {
	var reader io.Reader
	if body != nil {
		payload, _ := json.Marshal(body) // a dnsRecord always marshals
		reader = bytes.NewReader(payload)
	}
	u := strings.TrimRight(c.baseURL, "/") + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, reader)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+c.cfCfg.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()

	var env envelope
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return 0, fmt.Errorf("%s %s: HTTP %d, unreadable response: %w", method, path, resp.StatusCode, err)
	}
	if resp.StatusCode >= 300 || !env.Success {
		msgs := make([]string, 0, len(env.Errors))
		for _, e := range env.Errors {
			msgs = append(msgs, fmt.Sprintf("%d %s", e.Code, e.Message))
		}
		return 0, fmt.Errorf("%s %s: HTTP %d: %s", method, path, resp.StatusCode, strings.Join(msgs, "; "))
	}
	if out != nil {
		if err := json.Unmarshal(env.Result, out); err != nil {
			return 0, fmt.Errorf("%s %s: decoding result: %w", method, path, err)
		}
	}
	return env.ResultInfo.TotalPages, nil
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
