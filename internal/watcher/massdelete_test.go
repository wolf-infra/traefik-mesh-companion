package watcher

import (
	"context"
	"net/http"
	"testing"
)

// Repro: a resource that listed fine and then 404s (CRD briefly unavailable) must fail the list,
// not return an empty-but-successful view that lets cleanup delete its records.
func TestKubernetes_VanishingResourceFailsTheList(t *testing.T) {
	for _, path := range []string{"/apis/traefik.io/v1alpha1/ingressroutes", "/apis/networking.k8s.io/v1/ingresses"} {
		t.Run(path, func(t *testing.T) {
			api := &fakeAPI{}
			k, _ := newTestKube(t, api)
			if _, err := k.List(context.Background()); err != nil {
				t.Fatal(err)
			}
			api.mu.Lock()
			api.status = map[string]int{path: http.StatusNotFound}
			api.mu.Unlock()
			services, err := k.List(context.Background())
			if err == nil {
				t.Errorf("List() = %d services, nil error after %s went 404; processors would delete its records", len(services), path)
			}
		})
	}
}
