package watcher

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/moby/moby/client"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
	"github.com/wolf-361/traefik-mesh-companion/internal/traefik"
)

// DockerClient is an interface that allows us to mock the Docker socket during testing
type DockerClient interface {
	ContainerList(ctx context.Context, options client.ContainerListOptions) (client.ContainerListResult, error)
	Events(ctx context.Context, options client.EventsListOptions) client.EventsResult
}

// Docker discovers services from container labels on the Docker socket.
type Docker struct {
	cli   DockerClient
	retry time.Duration
}

func NewDocker() (*Docker, error) {
	cli, err := client.New(client.FromEnv)
	if err != nil {
		return nil, err
	}
	return &Docker{cli: cli, retry: 5 * time.Second}, nil
}

func (d *Docker) List(ctx context.Context) ([]core.Service, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	containers, err := d.cli.ContainerList(ctx, client.ContainerListOptions{All: true})
	if err != nil {
		return nil, err
	}

	var services []core.Service
	for _, c := range containers.Items {
		// Same parsing as Traefik: "true", "True", "1"... all enable the container.
		if enabled, _ := strconv.ParseBool(c.Labels["traefik.enable"]); !enabled {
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

// Watch follows container start/die/destroy events, reconnecting if the stream breaks. Each
// (re)connect triggers a sync, catching changes made before the stream was listening.
func (d *Docker) Watch(ctx context.Context, trigger chan<- struct{}) {
	eventFilter := client.Filters{}.Add("type", "container").Add("event", "start", "die", "destroy")

	slog.Info("Starting Docker socket watcher...")
	for {
		ev := d.cli.Events(ctx, client.EventsListOptions{Filters: eventFilter}) // returns once connected
		notify(trigger)
	stream:
		for {
			select {
			case <-ctx.Done():
				return
			case msg := <-ev.Messages:
				slog.Info("Container event triggered sync", "container", msg.Actor.Attributes["name"], "action", msg.Action)
				notify(trigger)
			case err := <-ev.Err:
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
