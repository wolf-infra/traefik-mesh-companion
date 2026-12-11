package monitor

import (
	"reflect"
	"testing"

	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

func TestRouters(t *testing.T) {
	if got := Routers(core.Service{}); !reflect.DeepEqual(got, []core.Router{{Name: "default"}}) {
		t.Errorf("worker service: got %+v", got)
	}
	rs := []core.Router{{Name: "web"}}
	if got := Routers(core.Service{Routers: rs}); !reflect.DeepEqual(got, rs) {
		t.Errorf("got %+v", got)
	}
}
