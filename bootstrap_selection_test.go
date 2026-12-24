package p2p

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testBootstrapAddr is a well-formed bootstrap peer address for the selection
// tests. Nothing dials it.
const testBootstrapAddr = "/ip4/127.0.0.1/tcp/9905/p2p/12D3KooWSoovh3vMWJpTMqC1Fj4X7Ywb58L2Wmaa968PG3oHrYjq"

// TestSelectBootstrapPeers covers bootstrap selection outside test mode, which
// getBootstrapAndRelayPeers short-circuits under testing.Testing(). The
// DisableDefaultBootstrapPeers case matters most: without it an empty
// BootstrapPeers list silently dials and relays through the public IPFS network.
func TestSelectBootstrapPeers(t *testing.T) {
	log := &DefaultLogger{}

	t.Run("empty list falls back to IPFS defaults", func(t *testing.T) {
		peers := selectBootstrapPeers(Config{}, log, false)
		require.NotEmpty(t, peers)
	})

	t.Run("DisableDefaultBootstrapPeers with empty list yields none", func(t *testing.T) {
		peers := selectBootstrapPeers(Config{DisableDefaultBootstrapPeers: true}, log, false)
		require.Empty(t, peers)
		require.NotNil(t, peers)
	})

	t.Run("custom peers are used regardless of the flag", func(t *testing.T) {
		for _, disable := range []bool{false, true} {
			peers := selectBootstrapPeers(Config{BootstrapPeers: []string{testBootstrapAddr}, DisableDefaultBootstrapPeers: disable}, log, false)
			require.Len(t, peers, 1)
		}
	})

	t.Run("test mode yields none", func(t *testing.T) {
		require.Empty(t, selectBootstrapPeers(Config{}, log, true))
	})
}

// The warning is tested through selectBootstrapPeers, since under go test
// NewClient never falls back to the public bootstrap peers.
func TestSelectBootstrapPeersWarnsAboutIPFSFallback(t *testing.T) {
	tests := []struct {
		name   string
		config Config
		warns  bool
	}{
		{name: "default", config: Config{}, warns: true},
		{name: "client mode", config: Config{DHTMode: "client"}, warns: true},
		{name: "another private prefix", config: Config{DHTProtocolPrefix: "/app"}, warns: true},
		{name: "ipfs prefix", config: Config{DHTProtocolPrefix: "/ipfs"}},
		{name: "DHT off", config: Config{DHTMode: dhtModeOff}},
		{name: "own bootstrap peers", config: Config{BootstrapPeers: []string{testBootstrapAddr}}},
		{name: "fallback disabled", config: Config{DisableDefaultBootstrapPeers: true}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logs := &captureLogger{}
			selectBootstrapPeers(tt.config, logs, false)

			if tt.warns {
				assert.Contains(t, logs.String(), "[WARN] The default IPFS bootstrap peers do not speak")
			} else {
				assert.NotContains(t, logs.String(), "[WARN]")
			}
		})
	}
}
