package kuma

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/breml/go-uptime-kuma-client/statuspage"
)

func TestGetStatusPageGroups(t *testing.T) {
	yes, no := true, false
	custom := "https://custom"
	tests := []struct {
		name    string
		status  int
		body    string
		want    []statuspage.PublicGroup
		wantErr bool
	}{
		{
			name:   "groups with monitors, sendUrl as 0/1, true/false or null",
			status: 200,
			body: `{"config":{},"publicGroupList":[
				{"id":3,"name":"Apps","weight":1,"monitorList":[{"id":7,"sendUrl":1,"url":"https://custom"},{"id":8,"sendUrl":0}]},
				{"id":4,"name":"Infra","weight":2,"monitorList":[{"id":9,"sendUrl":true},{"id":10,"sendUrl":false},{"id":11,"sendUrl":null}]},
				{"id":5,"name":"Empty","weight":3,"monitorList":[]}]}`,
			want: []statuspage.PublicGroup{
				{ID: 3, Name: "Apps", Weight: 1, MonitorList: []statuspage.PublicMonitor{{ID: 7, SendURL: &yes, URL: &custom}, {ID: 8, SendURL: &no}}},
				{ID: 4, Name: "Infra", Weight: 2, MonitorList: []statuspage.PublicMonitor{{ID: 9, SendURL: &yes}, {ID: 10, SendURL: &no}, {ID: 11}}},
				{ID: 5, Name: "Empty", Weight: 3},
			},
		},
		{name: "no groups", status: 200, body: `{"publicGroupList":[]}`, want: []statuspage.PublicGroup{}},
		{name: "unpublished or missing page", status: 404, body: `{"msg":"Not found"}`, wantErr: true},
		{name: "malformed JSON", status: 200, body: `{nope`, wantErr: true},
		{name: "unexpected sendUrl value", status: 200, body: `{"publicGroupList":[{"id":1,"monitorList":[{"id":1,"sendUrl":"yes"}]}]}`, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var gotPath string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.EscapedPath()
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			k := kumaConn{baseURL: srv.URL + "/", http: srv.Client()}

			got, err := k.GetStatusPageGroups(context.Background(), "home lab")
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if gotPath != "/api/status-page/home%20lab" {
				t.Errorf("path = %q (slug must be escaped, no double slash)", gotPath)
			}
			if !tc.wantErr && !reflect.DeepEqual(got, tc.want) {
				t.Errorf("groups =\n %+v\nwant\n %+v", got, tc.want)
			}
		})
	}

	t.Run("unreachable", func(t *testing.T) {
		srv := httptest.NewServer(http.NotFoundHandler())
		srv.Close()
		if _, err := (kumaConn{baseURL: srv.URL, http: srv.Client()}).GetStatusPageGroups(context.Background(), "x"); err == nil {
			t.Error("want error")
		}
	})
	t.Run("invalid base URL", func(t *testing.T) {
		if _, err := (kumaConn{baseURL: "http://bad\x7f", http: http.DefaultClient}).GetStatusPageGroups(context.Background(), "x"); err == nil {
			t.Error("want error")
		}
	})
}

func TestDialKumaReturnsTheHTTPAdapter(t *testing.T) {
	old := newKumaClient
	t.Cleanup(func() { newKumaClient = old })
	newKumaClient = fakeKumaConstructor
	api, err := dialKuma(context.Background(), "http://kuma:3001", "u", "p")
	if err != nil {
		t.Fatal(err)
	}
	conn, ok := api.(kumaConn)
	if !ok || conn.baseURL != "http://kuma:3001" || conn.http == nil || conn.Client == nil {
		t.Errorf("dialKuma() = %#v, want a kumaConn carrying the base URL", api)
	}
}
