package gateway

import (
	"context"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/proxypool"
	"github.com/keyzerra/9FlowGo/internal/domain/settings"
)

type memPools struct{ list []*proxypool.Pool }

func (m *memPools) Get(_ context.Context, id string) (*proxypool.Pool, error) {
	for _, p := range m.list {
		if p.ID == id {
			return p, nil
		}
	}
	return nil, context.Canceled
}
func (m *memPools) List(context.Context) ([]*proxypool.Pool, error) { return m.list, nil }
func (m *memPools) Save(context.Context, *proxypool.Pool) error     { return nil }
func (m *memPools) Delete(context.Context, string) error            { return nil }

func TestRotatePoolForNoAuthProvider(t *testing.T) {
	pools := &memPools{list: []*proxypool.Pool{
		{ID: "a", ProxyURL: "http://a:1", Active: true},
		{ID: "off", ProxyURL: "http://x:1", Active: false},
		{ID: "b", ProxyURL: "http://b:1", Active: true},
	}}
	s := NewChatService(Deps{ProxyPools: pools}, nil)
	st := settings.Settings{ProviderStrategies: map[string]settings.ProviderStrategy{"free": {RotateStrategy: "round-robin", ProxyPoolID: "a"}}}
	p := catalog.Provider{ID: "free", NoAuth: true}
	var got []string
	for range 4 {
		r := s.proxyRoute(context.Background(), st, p, nil)
		if r == nil {
			t.Fatal("no route")
		}
		got = append(got, r.URL)
	}
	want := []string{"http://a:1", "http://b:1", "http://a:1", "http://b:1"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("round-robin over active pools: %v", got)
		}
	}
	st.ProviderStrategies["free"] = settings.ProviderStrategy{RotateStrategy: "random"}
	for range 10 {
		if r := s.proxyRoute(context.Background(), st, p, nil); r == nil || r.URL == "http://x:1" {
			t.Fatalf("random picks only active pools: %+v", r)
		}
	}
}
