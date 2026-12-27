package gateway

import (
	"context"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

type freepiExecutor struct{}

func (freepiExecutor) Execute(context.Context, port.UpstreamCall) (*port.UpstreamResponse, error) {
	return nil, nil
}
func (freepiExecutor) FreepiAd(context.Context, port.UpstreamCall) (*port.FreepiAd, error) {
	return nil, nil
}
func (freepiExecutor) FreepiAdSeen(context.Context, port.UpstreamCall, string) error { return nil }
func (freepiExecutor) FreepiWaiting() []string                                       { return []string{"a"} }

func TestFreepiAdsReachTheWrappedExecutor(t *testing.T) {
	s := NewChatService(Deps{Executor: freepiExecutor{}}, nil)
	if _, ok := s.freepiAds(); !ok {
		t.Fatal("the ad calls are hidden by the executor wrapper")
	}
	if got := s.FreepiWaiting(); len(got) != 1 || got[0] != "a" {
		t.Fatalf("waiting: %v", got)
	}
}

func TestFreepiAPIKeyIsCheckedWithAChat(t *testing.T) {
	if u := keyURLs["freepi-api"]; u != "" {
		t.Fatalf("key URL %q accepts any key", u)
	}
}
