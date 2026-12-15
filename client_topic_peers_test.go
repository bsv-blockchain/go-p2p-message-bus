package p2p

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TopicPeers is nil for a topic the client has not joined, and lists a peer
// once both have joined the topic. It is reached through TopicPeerLister, as
// callers do.
func TestTopicPeers(t *testing.T) {
	a, b := newConnectedClients(t, eventuallyTimeout)

	var la Client = a
	lister, ok := la.(TopicPeerLister)
	require.True(t, ok, "client must implement TopicPeerLister")

	assert.Nil(t, lister.TopicPeers("never-joined"))

	const topic = "topic-peers-test"
	a.Subscribe(topic)
	b.Subscribe(topic)

	bID := b.host.ID().String()
	require.Eventually(t, func() bool {
		return slices.Contains(lister.TopicPeers(topic), bID)
	}, eventuallyTimeout, eventuallyTick)
}
