package twelvedata

import (
	"testing"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/config"
)

func TestHTTPClientTimeoutFollowsUpstreamTimeout(t *testing.T) {
	settings := config.Settings{UpstreamTimeout: 42 * time.Second}
	adapter := New(testManifest(t), settings)
	if adapter.client.Timeout != settings.UpstreamTimeout {
		t.Fatalf("HTTP client timeout = %s, want the configured upstream timeout %s", adapter.client.Timeout, settings.UpstreamTimeout)
	}
}
