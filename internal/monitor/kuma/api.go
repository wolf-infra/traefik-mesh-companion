package kuma

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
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
	Disconnect() error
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
	return dial(ctx, baseURL, username, password)
}

// dialKumaAutosetup is dialKuma for KUMA_AUTOSETUP: a Kuma that is not set up yet gets its
// first user from username and password. The library does not say whether it ran a setup, so
// TMC tells first: a fresh 2.x still asking for its database says so on /api/entry-page (and
// a plain login would only time out), otherwise a plain login goes first and the setup runs
// only when that fails because the server needs one.
func dialKumaAutosetup(ctx context.Context, baseURL, username, password string) (kumaAPI, error) {
	return autosetup(ctx, baseURL, username, password, false)
}

// dialKumaAutosetupDryRun is dialKumaAutosetup in dry run: it finds out the same way whether
// Kuma needs its first user, and logs that instead of creating it.
func dialKumaAutosetupDryRun(ctx context.Context, baseURL, username, password string) (kumaAPI, error) {
	return autosetup(ctx, baseURL, username, password, true)
}

// errSetupSkipped is the dial error when dry run left Kuma not set up.
var errSetupSkipped = errors.New("uptime Kuma is not set up, and dry run does not set it up")

func autosetup(ctx context.Context, baseURL, username, password string, dryRun bool) (kumaAPI, error) {
	if !askingForDatabase(ctx, baseURL) {
		api, err := dial(ctx, baseURL, username, password)
		if err == nil || !needsSetup(err) {
			return api, err
		}
	}
	if dryRun {
		slog.Info("[DRY RUN] Would create Uptime Kuma's first user", "username", username)
		return nil, errSetupSkipped
	}
	api, err := dial(ctx, baseURL, username, password, kumaClient.WithAutosetup())
	if err != nil {
		return nil, fmt.Errorf("first-run setup: %w", err)
	}
	slog.Info("Uptime Kuma was not set up: created its first user", "username", username)
	return api, nil
}

// askingForDatabase reports whether Kuma is on its database setup page, which a fresh 2.x
// shows before the "create admin" one. Any error means no: the login then finds out.
func askingForDatabase(ctx context.Context, baseURL string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/api/entry-page", nil)
	if err != nil {
		return false
	}
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	var page struct {
		Type string `json:"type"`
	}
	return json.NewDecoder(resp.Body).Decode(&page) == nil && page.Type == "setup-database"
}

// needsSetup reports whether a login failed because the server is not set up. A wrong
// password, a timeout or a network error is not something a setup fixes.
func needsSetup(err error) bool {
	var netErr net.Error
	return !errors.Is(err, kumaClient.ErrInvalidCredentials) &&
		!errors.Is(err, context.DeadlineExceeded) &&
		!errors.As(err, &netErr)
}

func dial(ctx context.Context, baseURL, username, password string, opts ...kumaClient.Option) (kumaAPI, error) {
	opts = append([]kumaClient.Option{kumaClient.WithConnectTimeout(connectTimeout)}, opts...)
	c, err := newKumaClient(ctx, baseURL, username, password, opts...)
	if err != nil {
		return nil, err // not a typed nil wrapped in the interface
	}
	return kumaConn{Client: c, baseURL: baseURL, http: &http.Client{Timeout: 10 * time.Second}}, nil
}
