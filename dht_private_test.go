package p2p

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipfs/go-cid"
	ds "github.com/ipfs/go-datastore"
	"github.com/libp2p/go-libp2p"
	dht "github.com/libp2p/go-libp2p-kad-dht"
	pb "github.com/libp2p/go-libp2p-kad-dht/pb"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	drouting "github.com/libp2p/go-libp2p/p2p/discovery/routing"
	"github.com/libp2p/go-libp2p/p2p/transport/tcp"
	"github.com/multiformats/go-multiaddr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	privateKadProtocol = protocol.ID("/p2p-msg-bus/kad/1.0.0")
	ipfsKadProtocol    = protocol.ID("/ipfs/kad/1.0.0")

	// discoveryTimeout allows for one tick of the 30s peer discovery loop.
	discoveryTimeout = 45 * time.Second
)

// newDHTTestClient starts a client on loopback with the default configuration,
// changed by configure.
func newDHTTestClient(t *testing.T, configure func(*Config)) *client {
	t.Helper()

	privKey, err := GeneratePrivateKey()
	require.NoError(t, err)

	cfg := Config{Name: "dht-test", PrivateKey: privKey, AllowPrivateIPs: true}
	if configure != nil {
		configure(&cfg)
	}

	cl, err := NewClient(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cl.Close()) })

	c, ok := cl.(*client)
	require.True(t, ok)

	return c
}

func connectClients(t *testing.T, from, to *client) {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), eventuallyTimeout)
	defer cancel()
	require.NoError(t, from.Connect(ctx, loopbackAddr(t, to)))
}

func waitForDHTPeer(t *testing.T, c *client) {
	t.Helper()
	require.Eventually(t, func() bool { return c.dht.RoutingTable().Size() > 0 }, eventuallyTimeout, eventuallyTick)
}

// topicDHTKey is the DHT key routing discovery advertises a topic under: the
// sha2-256 multihash of its name.
func topicDHTKey(topic string) []byte {
	sum := sha256.Sum256([]byte(topic))
	return append([]byte{0x12, 0x20}, sum[:]...)
}

// providerIDs returns the providers c's DHT holds for key, from its store and
// its write buffer. It makes no network query.
func providerIDs(ctx context.Context, c *client, key []byte) []peer.ID {
	providers, err := c.dht.ProviderStore().GetProviders(ctx, key)
	if err != nil {
		return nil
	}

	ids := make([]peer.ID, len(providers))
	for i, p := range providers {
		ids[i] = p.ID
	}

	return ids
}

// newBareHost returns a plain libp2p host on loopback, running none of this
// library's protocols.
func newBareHost(t *testing.T) host.Host {
	t.Helper()

	h, err := libp2p.New(
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.Transport(tcp.NewTCPTransport),
		libp2p.DisableRelay(),
		libp2p.DisableMetrics(),
		libp2p.ResourceManager(&network.NullResourceManager{}),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = h.Close() })

	return h
}

// openDHTStream connects h to server and opens a stream for protocol proto.
func openDHTStream(t *testing.T, h host.Host, server *client, proto protocol.ID) network.Stream {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), eventuallyTimeout)
	defer cancel()

	addr, err := multiaddr.NewMultiaddr(loopbackAddr(t, server))
	require.NoError(t, err)
	info, err := peer.AddrInfoFromP2pAddr(addr)
	require.NoError(t, err)
	require.NoError(t, h.Connect(ctx, *info))

	s, err := h.NewStream(ctx, server.host.ID(), proto)
	require.NoError(t, err)
	require.NoError(t, s.SetDeadline(time.Now().Add(eventuallyTimeout)))

	return s
}

// protoBytes appends a length-delimited protobuf field. The DHT messages the
// tests send are encoded by hand so that they need no further module.
func protoBytes(dst []byte, field uint64, data []byte) []byte {
	dst = binary.AppendUvarint(dst, field<<3|2)
	dst = binary.AppendUvarint(dst, uint64(len(data)))

	return append(dst, data...)
}

// dhtMessage encodes a DHT message's type and key.
func dhtMessage(typ pb.Message_MessageType, key []byte) []byte {
	return protoBytes(binary.AppendUvarint([]byte{1 << 3}, uint64(typ)), 2, key) //nolint:gosec // message types are small non-negative constants
}

// writeDHTMessage frames msg as the DHT protocol does.
func writeDHTMessage(t *testing.T, w io.Writer, msg []byte) {
	t.Helper()
	_, err := w.Write(append(binary.AppendUvarint(nil, uint64(len(msg))), msg...))
	require.NoError(t, err)
}

// announceProvider sends one ADD_PROVIDER for each key, naming h, and returns
// once the server has read them all.
func announceProvider(t *testing.T, h host.Host, server *client, keys ...[]byte) {
	t.Helper()

	// Message.Peer: id is field 1, addrs field 2.
	self := protoBytes(nil, 1, []byte(h.ID()))
	for _, addr := range h.Addrs() {
		self = protoBytes(self, 2, addr.Bytes())
	}

	s := openDHTStream(t, h, server, privateKadProtocol)
	for _, key := range keys {
		// Message: providerPeers is field 9.
		writeDHTMessage(t, s, protoBytes(dhtMessage(pb.Message_ADD_PROVIDER, key), 9, self))
	}

	require.NoError(t, s.CloseWrite())
	// ADD_PROVIDER has no reply: the server closes once it has read everything.
	_, err := io.ReadAll(s)
	require.NoError(t, err)
}

func TestDHTClientsFindEachOtherOnPrivateProtocol(t *testing.T) {
	const topic = "dht-private-topic"

	// No peer exchange, so gossip cannot be what connects a and b.
	noPX := func(cfg *Config) { cfg.DisablePeerExchange = true }
	s := newDHTTestClient(t, noPX) // server mode by default
	a := newDHTTestClient(t, noPX)
	b := newDHTTestClient(t, noPX)

	for _, c := range []*client{s, a, b} {
		require.Contains(t, c.host.Mux().Protocols(), privateKadProtocol)
		require.NotContains(t, c.host.Mux().Protocols(), ipfsKadProtocol)
	}

	connectClients(t, a, s)
	connectClients(t, b, s)
	waitForDHTPeer(t, a)
	waitForDHTPeer(t, b)

	a.Subscribe(topic)
	b.Subscribe(topic)

	require.Eventually(t, func() bool {
		return a.host.Network().Connectedness(b.host.ID()) == network.Connected
	}, discoveryTimeout, eventuallyTick)

	require.Eventually(t, func() bool {
		ids := providerIDs(t.Context(), s, topicDHTKey(topic))
		return len(ids) == 2
	}, discoveryTimeout, eventuallyTick, "the server holds both providers")
}

func TestDHTStockIPFSHostCannotStoreProviderRecords(t *testing.T) {
	const topic = "dht-stock-topic"

	s := newDHTTestClient(t, nil) // server mode by default

	h := newBareHost(t)
	stock, err := dht.New(h)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, stock.Close()) })

	ctx, cancel := context.WithTimeout(t.Context(), eventuallyTimeout)
	defer cancel()

	addr, err := multiaddr.NewMultiaddr(loopbackAddr(t, s))
	require.NoError(t, err)
	info, err := peer.AddrInfoFromP2pAddr(addr)
	require.NoError(t, err)
	require.NoError(t, h.Connect(ctx, *info))

	key := topicDHTKey(topic)
	c := cid.NewCidV1(cid.Raw, key)
	// The stock DHT takes a moment to adopt a peer it can use, so keep trying.
	require.Never(t, func() bool {
		provideCtx, provideCancel := context.WithTimeout(context.Background(), time.Second)
		defer provideCancel()
		_ = stock.Provide(provideCtx, c, true) // fails while the stock DHT has no peers

		return len(providerIDs(provideCtx, s, key)) > 0
	}, 3*time.Second, 100*time.Millisecond, "the server stored a record from a stock IPFS host")

	assert.NotContains(t, s.host.Mux().Protocols(), ipfsKadProtocol)
}

func TestDHTExplicitIPFSPrefix(t *testing.T) {
	c := newDHTTestClient(t, func(cfg *Config) { cfg.DHTProtocolPrefix = "/ipfs" })

	assert.Contains(t, c.host.Mux().Protocols(), ipfsKadProtocol)
	assert.NotContains(t, c.host.Mux().Protocols(), privateKadProtocol)
}

func TestDHTProviderRecordLimits(t *testing.T) {
	const (
		maxRecords  = 40
		maxPerPeer  = 10
		writeBuffer = 256
		onePeer     = 300
		manyPeers   = 400
	)

	s := newDHTTestClient(t, func(cfg *Config) {
		cfg.DHTMaxProviderRecords = maxRecords
		cfg.DHTMaxProviderRecordsPerPeer = maxPerPeer
	})

	// One provider, many keys.
	keys := make([][]byte, onePeer)
	for i := range keys {
		keys[i] = fmt.Appendf(nil, "one-peer-%d", i)
	}

	announceProvider(t, newBareHost(t), s, keys...)
	require.Equal(t, maxPerPeer, s.config.providerStore.recordCount())

	// Many providers, one key, with a lookup of that key early on.
	shared := []byte("shared-key")

	for i := range manyPeers {
		h := newBareHost(t)
		announceProvider(t, h, s, shared)
		require.NoError(t, h.Close())

		if i == 0 {
			require.Len(t, providerIDs(t.Context(), s, shared), 1)
		}
	}

	require.Equal(t, maxRecords, s.config.providerStore.recordCount())

	served := len(providerIDs(t.Context(), s, shared))
	require.GreaterOrEqual(t, served, maxRecords)
	require.LessOrEqual(t, served, maxRecords+writeBuffer)

	// With the store full, a normal pair still advertises and is found: s serves
	// their records, here still from the write buffer. Both are in client mode,
	// so they can only find each other through s.
	const topic = "dht-limits-topic"

	clientMode := func(cfg *Config) {
		cfg.DHTMode = "client"
		cfg.DisablePeerExchange = true
	}
	a := newDHTTestClient(t, clientMode)
	b := newDHTTestClient(t, clientMode)

	connectClients(t, a, s)
	connectClients(t, b, s)
	waitForDHTPeer(t, a)
	waitForDHTPeer(t, b)

	a.Subscribe(topic)
	b.Subscribe(topic)

	require.Eventually(t, func() bool {
		return a.host.Network().Connectedness(b.host.ID()) == network.Connected
	}, discoveryTimeout, eventuallyTick)
	require.Eventually(t, func() bool {
		return len(providerIDs(t.Context(), s, topicDHTKey(topic))) == 2
	}, discoveryTimeout, eventuallyTick)
}

func TestDHTCleanupIntervalRemovesExpiredRecords(t *testing.T) {
	store := newProviderRecordStore(0, 0)
	expired, fresh := recordKey("AAAA", "BBBB"), recordKey("CCCC", "BBBB")
	require.NoError(t, store.Put(t.Context(), expired, timeValue(time.Now().Add(-49*time.Hour))))
	require.NoError(t, store.Put(t.Context(), fresh, timeValue(time.Now())))

	newDHTTestClient(t, func(cfg *Config) {
		cfg.DHTCleanupInterval = 100 * time.Millisecond
		cfg.providerStore = store
	})

	// No lookup is made, so only the periodic cleanup can remove the record.
	has := func(key ds.Key) bool {
		found, err := store.Has(context.Background(), key)
		return err == nil && found
	}
	require.Eventually(t, func() bool { return !has(expired) }, eventuallyTimeout, eventuallyTick)
	assert.True(t, has(fresh))
}

// publishUntilReceived publishes from until a message of its arrives on inbox.
func publishUntilReceived(t *testing.T, from *client, topic string, inbox <-chan Message) {
	t.Helper()

	require.Eventually(t, func() bool {
		if err := from.Publish(context.Background(), topic, []byte(`"hello"`)); err != nil {
			return false
		}

		for {
			select {
			case m := <-inbox:
				if m.FromID == from.GetID() {
					return true
				}
			case <-time.After(200 * time.Millisecond):
				return false
			}
		}
	}, discoveryTimeout, eventuallyTick)
}

// A client on the private DHT and one on "/ipfs", as releases before
// DHTProtocolPrefix are, each know only a middle client.
func TestDHTPrivateAndIPFSPrefixClientsThroughMiddlePeer(t *testing.T) {
	const topic = "dht-mixed-topic"

	tests := []struct {
		name       string
		newDHTMode string
		// direct is whether the two end up directly connected.
		direct bool
	}{
		// Neither DHT can lead to the other, and the peer-address exchange is
		// only asked in DHT mode "off".
		{name: "DHT on", newDHTMode: "", direct: false},
		{name: "DHT off", newDHTMode: dhtModeOff, direct: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.direct && testing.Short() {
				t.Skip("the address exchange scans every 15s")
			}

			middle := newDHTTestClient(t, nil)
			newer := newDHTTestClient(t, func(cfg *Config) { cfg.DHTMode = tt.newDHTMode })
			older := newDHTTestClient(t, func(cfg *Config) { cfg.DHTProtocolPrefix = "/ipfs" })

			middle.Subscribe(topic)
			newerInbox := newer.Subscribe(topic)
			olderInbox := older.Subscribe(topic)

			connectClients(t, newer, middle)
			connectClients(t, older, middle)

			publishUntilReceived(t, newer, topic, olderInbox)
			publishUntilReceived(t, older, topic, newerInbox)

			direct := func() bool {
				return newer.host.Network().Connectedness(older.host.ID()) == network.Connected
			}
			if tt.direct {
				require.Eventually(t, direct, discoveryTimeout, eventuallyTick)
			} else {
				require.Never(t, direct, 5*time.Second, 100*time.Millisecond)
			}
		})
	}
}

func TestDHTAdvertisesToFirstPeerFoundLate(t *testing.T) {
	if testing.Short() {
		t.Skip("waits out the 10s DHT peer timeout")
	}

	const topic = "dht-late-topic"

	s := newDHTTestClient(t, nil) // server mode by default
	logs := &captureLogger{}
	a := newDHTTestClient(t, func(cfg *Config) { cfg.Logger = logs })

	// Subscribing before there is any DHT peer: only the wait for the first one
	// is left to announce the topic.
	a.Subscribe(topic)
	require.Eventually(t, func() bool {
		return strings.Contains(logs.String(), "No DHT peers after 10s")
	}, 20*time.Second, 100*time.Millisecond)

	connectClients(t, a, s)

	require.Eventually(t, func() bool {
		return len(providerIDs(t.Context(), s, topicDHTKey(topic))) == 1
	}, eventuallyTimeout, eventuallyTick)
	assert.Equal(t, 1, strings.Count(logs.String(), "No DHT peers after 10s"))
}

// countingContentRouting counts the announcements made through it.
type countingContentRouting struct{ provides atomic.Int32 }

func (r *countingContentRouting) Provide(context.Context, cid.Cid, bool) error {
	r.provides.Add(1)
	return nil
}

func (r *countingContentRouting) FindProvidersAsync(context.Context, cid.Cid, int) <-chan peer.AddrInfo {
	ch := make(chan peer.AddrInfo)
	close(ch)

	return ch
}

// A DHT server can lose a record, so one announcement of a topic is not enough.
func TestDHTAdvertisesTopicsAgain(t *testing.T) {
	const topic = "dht-again-topic"

	s := newDHTTestClient(t, nil) // server mode by default
	a := newDHTTestClient(t, func(cfg *Config) { cfg.dhtReadvertiseInterval = 50 * time.Millisecond })
	connectClients(t, a, s)
	waitForDHTPeer(t, a)

	_, err := a.joinedTopic(topic)
	require.NoError(t, err)

	routing := &countingContentRouting{}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})

	go func() {
		defer close(done)
		a.waitForDHTAndAdvertise(ctx, drouting.NewRoutingDiscovery(routing))
	}()

	assert.Eventually(t, func() bool { return routing.provides.Load() >= 3 }, eventuallyTimeout, eventuallyTick)
	cancel()

	select {
	case <-done:
	case <-time.After(eventuallyTimeout):
		require.Fail(t, "still advertising after its context ended")
	}
}

func TestDHTPutValue(t *testing.T) {
	tests := []struct {
		name     string
		prefix   string
		proto    protocol.ID
		accepted bool
	}{
		{name: "private DHT refuses it", prefix: "", proto: privateKadProtocol, accepted: false},
		// The control: the same message is well formed and stored.
		{name: "ipfs DHT accepts it", prefix: "/ipfs", proto: ipfsKadProtocol, accepted: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newDHTTestClient(t, func(cfg *Config) {
				cfg.DHTProtocolPrefix = tt.prefix
			})
			h := newBareHost(t)

			// A public key record, the simplest value the DHT validates.
			key := []byte("/pk/" + string(h.ID()))
			value, err := crypto.MarshalPublicKey(h.Peerstore().PubKey(h.ID()))
			require.NoError(t, err)

			// Record: key is field 1, value field 2. Message: record is field 3.
			record := protoBytes(protoBytes(nil, 1, key), 2, value)

			stream := openDHTStream(t, h, s, tt.proto)
			writeDHTMessage(t, stream, protoBytes(dhtMessage(pb.Message_PUT_VALUE, key), 3, record))
			require.NoError(t, stream.CloseWrite())

			// An accepted PUT_VALUE is echoed back; a refused one resets the
			// stream.
			reply, err := io.ReadAll(stream)
			if tt.accepted {
				require.NoError(t, err)
				assert.NotEmpty(t, reply)
			} else {
				require.Error(t, err)
				assert.Empty(t, reply)
			}
		})
	}
}

func TestNewClientDHTConfigValidation(t *testing.T) {
	tests := []struct {
		name    string
		config  Config
		wantErr error
		wantMsg string
	}{
		{name: "default", config: Config{}},
		{name: "ipfs", config: Config{DHTProtocolPrefix: "/ipfs"}},
		{name: "several segments", config: Config{DHTProtocolPrefix: "/app/test"}},
		{name: "positive limits", config: Config{DHTMaxProviderRecords: 1, DHTMaxProviderRecordsPerPeer: 1}},
		{name: "no leading slash", config: Config{DHTProtocolPrefix: "ipfs"}, wantErr: ErrInvalidDHTProtocolPrefix, wantMsg: `"ipfs"`},
		{name: "trailing slash", config: Config{DHTProtocolPrefix: "/app/"}, wantErr: ErrInvalidDHTProtocolPrefix, wantMsg: `"/app/"`},
		{name: "only a slash", config: Config{DHTProtocolPrefix: "/"}, wantErr: ErrInvalidDHTProtocolPrefix, wantMsg: `"/"`},
		{name: "empty segment", config: Config{DHTProtocolPrefix: "/a//b"}, wantErr: ErrInvalidDHTProtocolPrefix, wantMsg: `"/a//b"`},
		{name: "space", config: Config{DHTProtocolPrefix: "/a b"}, wantErr: ErrInvalidDHTProtocolPrefix, wantMsg: `"/a b"`},
		{name: "newline", config: Config{DHTProtocolPrefix: "/a\n"}, wantErr: ErrInvalidDHTProtocolPrefix, wantMsg: `"/a\n"`},
		{
			name:    "checked with the DHT off",
			config:  Config{DHTMode: dhtModeOff, DHTProtocolPrefix: "app"},
			wantErr: ErrInvalidDHTProtocolPrefix, wantMsg: `"app"`,
		},
		{name: "negative total", config: Config{DHTMaxProviderRecords: -1}, wantErr: ErrInvalidDHTProviderLimit, wantMsg: "DHTMaxProviderRecords is -1"},
		{
			name:    "negative per peer",
			config:  Config{DHTMode: dhtModeOff, DHTMaxProviderRecordsPerPeer: -1},
			wantErr: ErrInvalidDHTProviderLimit, wantMsg: "DHTMaxProviderRecordsPerPeer is -1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			privKey, err := GeneratePrivateKey()
			require.NoError(t, err)

			cfg := tt.config
			cfg.Name = "dht-validation"
			cfg.PrivateKey = privKey

			c, err := NewClient(cfg)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				assert.Contains(t, err.Error(), tt.wantMsg)
				assert.Nil(t, c)

				return
			}

			require.NoError(t, err)
			require.NoError(t, c.Close())
		})
	}
}
