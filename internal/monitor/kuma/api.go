package kuma

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	kumaClient "github.com/breml/go-uptime-kuma-client"
	"github.com/breml/go-uptime-kuma-client/monitor"
	"github.com/breml/go-uptime-kuma-client/statuspage"
	"github.com/breml/go-uptime-kuma-client/tag"
)

// kumaAPI is the part of the Uptime Kuma Socket.io client TMC uses; tests replace it with a fake.
type kumaAPI interface {
	GetMonitors(ctx context.Context) ([]monitor.Base, error)
	CreateMonitor(ctx context.Context, mon monitor.Monitor) (int64, error)
	GetTags(ctx context.Context) ([]tag.Tag, error)
	CreateTag(ctx context.Context, t tag.Tag) (int64, error)
	AddMonitorTag(ctx context.Context, tagID, monitorID int64, value string) (*tag.MonitorTag, error)
	GetStatusPages(ctx context.Context) (map[int64]statuspage.StatusPage, error)
	GetStatusPage(ctx context.Context, slug string) (*statuspage.StatusPage, error)
	AddStatusPage(ctx context.Context, title, slug string) error
	SaveStatusPage(ctx context.Context, sp *statuspage.StatusPage) ([]statuspage.PublicGroup, error)
	// GetStatusPageGroups returns a page's groups. GetStatusPage never includes them.
	GetStatusPageGroups(ctx context.Context, slug string) ([]statuspage.PublicGroup, error)
}

var _ kumaAPI = kumaConn{}

// kumaConn adds what the Socket.io client lacks: the Socket.io getStatusPage event does not
// return a page's groups, so they are read from Kuma's public HTTP API instead.
type kumaConn struct {
	*kumaClient.Client
	baseURL string
	http    *http.Client
}

// GetStatusPageGroups reads GET /api/status-page/<slug>. It only works for published pages,
// which is what AddStatusPage creates.
func (k kumaConn) GetStatusPageGroups(ctx context.Context, slug string) ([]statuspage.PublicGroup, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(k.baseURL, "/")+"/api/status-page/"+url.PathEscape(slug), nil)
	if err != nil {
		return nil, err
	}
	resp, err := k.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("reading status page %q: HTTP %d", slug, resp.StatusCode)
	}
	// The public API returns sendUrl as 0/1 where the Socket.io API uses booleans, so decode
	// it separately and keep it: saving without it would reset the per-monitor setting.
	var body struct {
		PublicGroupList []struct {
			ID          int64  `json:"id"`
			Name        string `json:"name"`
			Weight      int    `json:"weight"`
			MonitorList []struct {
				ID      int64    `json:"id"`
				SendURL flexBool `json:"sendUrl"`
				URL     *string  `json:"url"`
			} `json:"monitorList"`
		} `json:"publicGroupList"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("decoding status page %q: %w", slug, err)
	}
	groups := make([]statuspage.PublicGroup, 0, len(body.PublicGroupList))
	for _, g := range body.PublicGroupList {
		group := statuspage.PublicGroup{ID: g.ID, Name: g.Name, Weight: g.Weight}
		for _, m := range g.MonitorList {
			group.MonitorList = append(group.MonitorList, statuspage.PublicMonitor{ID: m.ID, SendURL: m.SendURL.ptr, URL: m.URL})
		}
		groups = append(groups, group)
	}
	return groups, nil
}

// flexBool decodes true/false, 1/0 or null into an optional bool.
type flexBool struct{ ptr *bool }

func (b *flexBool) UnmarshalJSON(data []byte) error {
	var v bool
	switch string(data) {
	case "null":
		return nil
	case "true", "1":
		v = true
	case "false", "0":
		v = false
	default:
		return fmt.Errorf("sendUrl: unexpected value %s", data)
	}
	b.ptr = &v
	return nil
}

// connectTimeout bounds a connection attempt. Without it the client retries an unreachable
// server forever, so the background connect never finishes and is never retried.
var connectTimeout = 30 * time.Second

// newKumaClient is the library constructor; tests replace it.
var newKumaClient = kumaClient.New

// dialKuma connects and logs in to Uptime Kuma.
func dialKuma(ctx context.Context, baseURL, username, password string) (kumaAPI, error) {
	c, err := newKumaClient(ctx, baseURL, username, password, kumaClient.WithConnectTimeout(connectTimeout))
	if err != nil {
		return nil, err // not a typed nil wrapped in the interface
	}
	return kumaConn{Client: c, baseURL: baseURL, http: &http.Client{Timeout: 10 * time.Second}}, nil
}
