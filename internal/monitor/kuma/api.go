package kuma

import (
	"context"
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
}

var _ kumaAPI = (*kumaClient.Client)(nil)

// connectTimeout bounds a connection attempt. Without it the client retries an unreachable
// server forever, so the background connect never finishes and is never retried.
var connectTimeout = 30 * time.Second

// newKumaClient is the library constructor; tests replace it.
var newKumaClient = kumaClient.New

// dialKuma connects and logs in to Uptime Kuma.
func dialKuma(ctx context.Context, url, username, password string) (kumaAPI, error) {
	c, err := newKumaClient(ctx, url, username, password, kumaClient.WithConnectTimeout(connectTimeout))
	if err != nil {
		return nil, err // not a typed nil wrapped in the interface
	}
	return c, nil
}
