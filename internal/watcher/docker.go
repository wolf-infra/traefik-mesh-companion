package watcher

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/events"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/client"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
	"github.com/wolf-361/traefik-mesh-companion/internal/traefik"
)

// DockerClient is an interface that allows us to mock the Docker socket during testing
type DockerClient interface {
	ContainerList(ctx context.Context, options container.ListOptions) ([]container.Summary, error)
	Events(ctx context.Context, options events.ListOptions) (<-chan events.Message, <-chan error)
}

// Docker discovers services from container labels on the Docker socket.
type Docker struct {
	cli   DockerClient
	retry time.Duration
}

func NewDocker() (*Docker, error) {
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		return nil, err
	}
	return &Docker{cli: cli, retry: 5 * time.Second}, nil
}

func (d *Docker) List(ctx context.Context) ([]core.Service, error) {
	containers, err := d.cli.ContainerList(ctx, container.ListOptions{All: true})
	if err != nil {
		return nil, err
	}

	var services []core.Service
	for _, c := range containers {
		if c.Labels["traefik.enable"] != "true" {
			continue
		}
		name := "unknown" // Safely handle missing names
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}
		services = append(services, traefik.ServiceFromLabels(name, c.Labels))
	}
	return services, nil
}

// Watch follows container start/die/destroy events, reconnecting if the stream breaks.
func (d *Docker) Watch(ctx context.Context, trigger chan<- struct{}) {
	eventFilter := filters.NewArgs()
	eventFilter.Add("type", "container")
	eventFilter.Add("event", "start")
	eventFilter.Add("event", "die")
	eventFilter.Add("event", "destroy")

	slog.Info("Starting Docker socket watcher...")
	for {
		msgs, errs := d.cli.Events(ctx, events.ListOptions{Filters: eventFilter})
	stream:
		for {
			select {
			case <-ctx.Done():
				return
			case msg := <-msgs:
				slog.Info("Container event triggered sync", "container", msg.Actor.Attributes["name"], "action", msg.Action)
				notify(trigger)
			case err := <-errs:
				slog.Error("Docker event stream error, reconnecting", "error", err)
				break stream
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(d.retry): // Prevent log spam
		}
	}
}
