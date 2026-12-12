package watcher

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/events"
	"github.com/moby/moby/client"
)

type MockDockerClient struct {
	Containers []container.Summary
	ListErr    error
	MsgChan    chan events.Message
	ErrChan    chan error
	streams    int
}

func (m *MockDockerClient) ContainerList(context.Context, client.ContainerListOptions) (client.ContainerListResult, error) {
	return client.ContainerListResult{Items: m.Containers}, m.ListErr
}

func (m *MockDockerClient) Events(context.Context, client.EventsListOptions) client.EventsResult {
	m.streams++
	return client.EventsResult{Messages: m.MsgChan, Err: m.ErrChan}
}

func TestDocker_List(t *testing.T) {
	d := &Docker{cli: &MockDockerClient{Containers: []container.Summary{
		{
			Names:  []string{"/app-1"},
			Labels: map[string]string{"traefik.enable": "true", "traefik.http.routers.web.rule": "Host(`app.local`, `app.remote`)"},
		},
		{Labels: map[string]string{"traefik.enable": "true"}},
		{Names: []string{"/ignored-app"}, Labels: map[string]string{"traefik.enable": "false"}},
	}}}

	services, err := d.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(services) != 2 {
		t.Fatalf("expected 2 services, got %d", len(services))
	}
	if services[0].Name != "app-1" || services[1].Name != "unknown" {
		t.Errorf("names = %q, %q", services[0].Name, services[1].Name)
	}
	if want := []string{"app.local", "app.remote"}; !reflect.DeepEqual(services[0].Hosts, want) {
		t.Errorf("hosts = %v, want %v", services[0].Hosts, want)
	}
}

func TestDocker_ListError(t *testing.T) {
	d := &Docker{cli: &MockDockerClient{ListErr: errors.New("docker socket disconnected")}}
	if _, err := d.List(context.Background()); err == nil {
		t.Error("expected error")
	}
}

func TestDocker_WatchEventsAndReconnect(t *testing.T) {
	cli := &MockDockerClient{MsgChan: make(chan events.Message, 1), ErrChan: make(chan error, 1)}
	d := &Docker{cli: cli, retry: time.Millisecond}
	trigger := make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { d.Watch(ctx, trigger); close(done) }()

	cli.MsgChan <- events.Message{Action: "start"}
	select {
	case <-trigger:
	case <-time.After(time.Second):
		t.Fatal("event did not trigger a sync")
	}

	cli.ErrChan <- errors.New("stream broke")
	time.Sleep(50 * time.Millisecond)
	cancel()
	<-done
	if cli.streams < 2 {
		t.Errorf("expected a reconnect, got %d streams", cli.streams)
	}
}

func TestDocker_WatchStopsDuringRetry(t *testing.T) {
	errs := make(chan error, 1)
	errs <- errors.New("boom")
	d := &Docker{cli: &MockDockerClient{ErrChan: errs}, retry: time.Hour}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	d.Watch(ctx, make(chan struct{}, 1)) // must return despite the 1h retry
}

func TestNewDocker(t *testing.T) {
	if _, err := NewDocker(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DOCKER_HOST", "::invalid")
	if _, err := NewDocker(); err == nil {
		t.Error("expected error for invalid DOCKER_HOST")
	}
}

func TestDocker_ListTraefikEnableParsing(t *testing.T) {
	tests := map[string]bool{"true": true, "True": true, "TRUE": true, "1": true, "t": true,
		"false": false, "0": false, "": false, "yes": false, "enabled": false}
	for value, want := range tests {
		d := &Docker{cli: &MockDockerClient{Containers: []container.Summary{
			{Names: []string{"/app"}, Labels: map[string]string{"traefik.enable": value}},
		}}}
		services, err := d.List(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if got := len(services) == 1; got != want {
			t.Errorf("traefik.enable=%q: discovered=%v, want %v", value, got, want)
		}
	}
}

func TestDocker_ListNames(t *testing.T) {
	d := &Docker{cli: &MockDockerClient{Containers: []container.Summary{
		{Names: []string{"/first", "/alias"}, Labels: map[string]string{"traefik.enable": "true"}},
		{Names: []string{"no-slash"}, Labels: map[string]string{"traefik.enable": "true"}},
		{Names: []string{}, Labels: map[string]string{"traefik.enable": "true"}},
	}}}
	services, _ := d.List(context.Background())
	var names []string
	for _, s := range services {
		names = append(names, s.Name)
	}
	if want := []string{"first", "no-slash", "unknown"}; !reflect.DeepEqual(names, want) {
		t.Errorf("names = %v, want %v", names, want)
	}
}

func TestDocker_ListEmpty(t *testing.T) {
	services, err := (&Docker{cli: &MockDockerClient{}}).List(context.Background())
	if err != nil || len(services) != 0 {
		t.Errorf("List() = %v, %v; want no services and no error", services, err)
	}
}
