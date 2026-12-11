package p2p

import (
	"runtime/debug"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestPubSubVersionPinned fails when go-libp2p-pubsub moves off v0.19.x. The
// topic peer watchdog depends on that version's internals: the writer-respawn
// budget in backoff.go (MaxBackoffAttempts, TimeToLive) behind
// maxResetsPerCooldown and resetCooldown, the dead-peer handling that
// resetPeerStreams works around, and the EvtPeerProtocolsUpdated path that
// repairWriter uses. On an upgrade, re-check each against the new source, and
// whether the upstream fix (libp2p/go-libp2p-pubsub#738) landed: it removes the
// stream reset race and may make the watchdog unnecessary. Then update the
// references in topic_peer_watchdog.go and this pin.
func TestPubSubVersionPinned(t *testing.T) {
	info, ok := debug.ReadBuildInfo()
	require.True(t, ok, "no build info")

	for _, dep := range info.Deps {
		if dep.Path != "github.com/libp2p/go-libp2p-pubsub" {
			continue
		}

		if dep.Replace != nil {
			dep = dep.Replace
		}

		require.True(t, strings.HasPrefix(dep.Version, "v0.19."),
			"go-libp2p-pubsub is %s; re-verify the topic peer watchdog's pubsub assumptions (see this test's doc)", dep.Version)

		return
	}

	t.Fatal("go-libp2p-pubsub not found in build info")
}
