package p2p

import (
	"context"
	"errors"

	"github.com/libp2p/go-libp2p/core/connmgr"
	"github.com/libp2p/go-libp2p/core/control"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
)

// PeerDisconnector is implemented by the Client that NewClient returns. It is
// a separate interface so that adding it does not break other implementations
// of Client.
type PeerDisconnector interface {
	// DisconnectPeer closes every connection to peerID. Disconnecting a peer
	// that is not connected is not an error; after Close it returns
	// ErrClientClosed.
	//
	// Closing a connection does not stop the peer coming back: DHT and pubsub
	// can redial any peer within milliseconds. Without a block,
	// DisconnectPeer may have no lasting effect. To keep a peer away, use
	// Client.BlockPeer, which also closes its connections, or refuse it in
	// Config.ConnectionGater too.
	DisconnectPeer(ctx context.Context, peerID peer.ID) error
}

var _ PeerDisconnector = (*client)(nil)

// ErrClientClosed is returned by PeerDisconnector.DisconnectPeer after Close.
// Publish also returns it, wrapped, when it would have to join a new topic
// after Close.
var ErrClientClosed = errors.New("client is closed")

// DisconnectPeer closes every connection to peerID. See PeerDisconnector.
func (c *client) DisconnectPeer(ctx context.Context, peerID peer.ID) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	c.mu.RLock()
	closed := c.closed
	c.mu.RUnlock()

	if closed {
		return ErrClientClosed
	}

	return c.host.Network().ClosePeer(peerID)
}

// hostGater returns the gater to install on the host: the client's own
// admission gater (Block rules and, unless private IPs are allowed, the
// private-range blocks), followed by the caller's gater if one is configured.
// libp2p accepts only one gater per host, so with a caller gater the two are
// installed as one gaterChain.
func hostGater(admission *connAdmission, caller connmgr.ConnectionGater, log logger) connmgr.ConnectionGater {
	if caller == nil {
		return admission.gater
	}

	log.Infof("Caller-supplied connection gater enabled")

	return gaterChain{admission.gater, caller}
}

// gaterChain admits a connection only if every gater in it does, consulting
// them in order and stopping at the first refusal.
type gaterChain []connmgr.ConnectionGater

func (g gaterChain) InterceptPeerDial(p peer.ID) bool {
	for _, gater := range g {
		if !gater.InterceptPeerDial(p) {
			return false
		}
	}

	return true
}

func (g gaterChain) InterceptAddrDial(p peer.ID, addr multiaddr.Multiaddr) bool {
	for _, gater := range g {
		if !gater.InterceptAddrDial(p, addr) {
			return false
		}
	}

	return true
}

func (g gaterChain) InterceptAccept(addrs network.ConnMultiaddrs) bool {
	for _, gater := range g {
		if !gater.InterceptAccept(addrs) {
			return false
		}
	}

	return true
}

func (g gaterChain) InterceptSecured(dir network.Direction, p peer.ID, addrs network.ConnMultiaddrs) bool {
	for _, gater := range g {
		if !gater.InterceptSecured(dir, p, addrs) {
			return false
		}
	}

	return true
}

func (g gaterChain) InterceptUpgraded(conn network.Conn) (bool, control.DisconnectReason) {
	for _, gater := range g {
		if allow, reason := gater.InterceptUpgraded(conn); !allow {
			return false, reason
		}
	}

	return true, 0
}
