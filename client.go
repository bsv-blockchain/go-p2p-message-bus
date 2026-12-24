// Package p2p provides a peer-to-peer messaging client built on libp2p.
// It supports topic-based publish/subscribe messaging with automatic peer discovery,
// NAT traversal, and relay functionality.
package p2p

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"github.com/libp2p/go-libp2p"
	dht "github.com/libp2p/go-libp2p-kad-dht"
	"github.com/libp2p/go-libp2p-kad-dht/records"
	pubsub "github.com/libp2p/go-libp2p-pubsub"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/peerstore"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/libp2p/go-libp2p/p2p/discovery/mdns"
	drouting "github.com/libp2p/go-libp2p/p2p/discovery/routing"
	"github.com/libp2p/go-libp2p/p2p/net/connmgr"
	"github.com/libp2p/go-libp2p/p2p/transport/tcp"
	"github.com/multiformats/go-multiaddr"
	madns "github.com/multiformats/go-multiaddr-dns"
)

const (
	// peerAddressRequestProtocol is the original peer-address request protocol.
	// The requester writes an encoded peer ID in a single call and does not
	// half-close, so the responder has to treat one read as the whole request.
	peerAddressRequestProtocol = "/p2p-msg-bus/peer-addr-request/1.0.0"

	// peerAddressRequestProtocolV2 differs from 1.0.0 only in framing: the
	// requester half-closes after writing the peer ID, so the responder reads
	// to EOF and reassembles a fragmented request correctly. Requesters offer
	// both and fall back to 1.0.0 against older peers.
	peerAddressRequestProtocolV2 = "/p2p-msg-bus/peer-addr-request/1.1.0"

	// peerAddressStreamTimeout bounds how long either side of a peer-address
	// exchange waits on the stream. Without it a peer that opens a stream and
	// never writes pins a handler goroutine and a stream for the life of the
	// connection, and a requester wedges on a peer that never answers.
	peerAddressStreamTimeout = 10 * time.Second

	// defaultPeerDiscoveryTimeout bounds one DHT FindPeers call and the read of
	// its result channel. The lookup context is cancelled with the reader so a
	// provider found later cannot block a kad-dht query goroutine forever on the
	// unbuffered provider channel.
	defaultPeerDiscoveryTimeout = 10 * time.Second

	// defaultDHTReadvertiseInterval is the time between two announcements of the
	// joined topics on the DHT. It is the longest interval go-libp2p's
	// RoutingDiscovery asks for, well inside the 48h a record lasts.
	defaultDHTReadvertiseInterval = 3 * time.Hour

	// maxPeerIDRequestBytes bounds the encoded peer ID a requester may send.
	// Encoded peer IDs are well under 128 bytes.
	maxPeerIDRequestBytes = 128

	// minPeerIDBytes is the shortest decoded peer ID libp2p produces: a sha256
	// multihash (34 bytes); identity multihashes of supported keys are longer.
	// Anything shorter is a prefix that happened to decode, not a real peer.
	minPeerIDBytes = 34

	// maxSharedPeerAddresses caps the addresses exchanged for one peer in either
	// direction, so a responder cannot stuff a requester's peerstore and a
	// responder never emits a reply its peers would reject as oversized.
	maxSharedPeerAddresses = 32

	// maxPeerAddressResponseBytes bounds the JSON address list a responder may
	// send; maxSharedPeerAddresses multiaddrs fit comfortably.
	maxPeerAddressResponseBytes = 8 * 1024

	// peerAddressRetryInterval is how long a failed address lookup for a topic
	// peer is remembered before it is attempted again.
	peerAddressRetryInterval = 5 * time.Minute

	// maxConcurrentAddrLookups caps the outbound peer-address lookups running at
	// once. Each lookup walks every connected peer, so without a cap one scan over
	// a large topic peer set would start a goroutine per unconnected peer at once.
	maxConcurrentAddrLookups = 16

	// defaultPeerCacheTTL is how long a peer stays in the peer cache after it was
	// last seen connected, when Config.PeerCacheTTL is zero.
	defaultPeerCacheTTL = 24 * time.Hour

	// peerCacheSaveInterval is the least time between two peer cache writes.
	// Connection events request a save; requests within one interval coalesce.
	peerCacheSaveInterval = 30 * time.Second

	// maxCachedPeers caps the peer cache, keeping the most recently seen peers.
	// Every cached peer is dialed at once on startup, so the cap stays near the
	// connection manager's watermarks rather than the number of peers seen.
	maxCachedPeers = 100

	// peerAddressRequestWindow and peerAddressRequestsPerWindow bound how many
	// inbound address requests a single peer may open; excess streams are reset.
	// A legitimate peer asks each neighbour once per unknown topic peer per 15s
	// scan, so a cold-starting node on a large topic can burst several hundred.
	peerAddressRequestWindow     = time.Minute
	peerAddressRequestsPerWindow = 512
)

var (
	// ErrNameRequired is returned when Config.Name is not provided.
	ErrNameRequired = errors.New("config.Name is required")
	// ErrPrivateKeyRequired is returned when Config.PrivateKey is not provided.
	ErrPrivateKeyRequired = errors.New("config.PrivateKey is required")
	// ErrInvalidDHTProtocolPrefix is returned when Config.DHTProtocolPrefix is
	// not a usable protocol prefix.
	ErrInvalidDHTProtocolPrefix = errors.New("invalid config.DHTProtocolPrefix")
	// ErrInvalidDHTProviderLimit is returned when a provider record limit is
	// negative.
	ErrInvalidDHTProviderLimit = errors.New("invalid DHT provider record limit")

	errPeerIDRequestTooLarge       = errors.New("peer address request exceeds size limit")
	errPeerIDRequestInvalid        = errors.New("peer address request is not a valid peer ID")
	errPeerAddressResponseTooLarge = errors.New("peer address response exceeds size limit")
)

// Compile-time check to ensure client implements Client interface
var _ Client = (*client)(nil)

// client represents a P2P messaging client implementation.
type client struct {
	config Config
	host   host.Host
	dht    *dht.IpfsDHT
	pubsub *pubsub.PubSub
	topics map[string]*pubsub.Topic
	subs   map[string]*pubsub.Subscription
	mu     sync.RWMutex
	// joinMu serializes pubsub.Join, which allows one Join per topic. It is
	// separate from mu because Join waits for the pubsub event loop and only
	// gives up when the client context is cancelled, and Close takes mu before
	// it cancels that context. Close must never take joinMu; lock order is
	// joinMu then mu.
	joinMu sync.Mutex
	// readers tracks every Subscribe goroutine. Each one owns its message
	// channel and closes it on exit; Close cancels the context, then waits
	// here before tearing down the host, so no reader can ever send on a
	// channel that has already been closed under it.
	readers sync.WaitGroup
	// closed is set under mu by Close before it waits on readers, so a
	// concurrent Subscribe cannot add a reader to a draining WaitGroup.
	closed           bool
	peerTracker      *peerTracker
	ctx              context.Context //nolint:containedctx // Client manages its own lifecycle
	cancel           context.CancelFunc
	mdnsService      mdns.Service
	logger           logger
	routingDiscovery *drouting.RoutingDiscovery
	discoverNow      chan struct{}
	// peerDiscoveryTimeout bounds one DHT peer lookup and the read of its result
	// channel. Defaults to defaultPeerDiscoveryTimeout; tests shorten it.
	peerDiscoveryTimeout time.Duration

	// peerAddrStreamTimeout is the per-stream deadline for the peer-address
	// exchange. Defaults to peerAddressStreamTimeout; tests shorten it.
	peerAddrStreamTimeout time.Duration
	// peerAddrLimiter enforces the per-peer inbound peer-address request budget.
	peerAddrLimiter *peerAddressLimiter
	// addrLookupsInFlight holds the targets currently being looked up so the
	// retry loop never runs two lookups for one target concurrently.
	addrLookupsMu       sync.Mutex
	addrLookupsInFlight map[peer.ID]struct{}

	// peerCacheMu serializes peer cache read-merge-write cycles.
	peerCacheMu sync.Mutex
	// peerCacheSaveReq carries save requests to the single cache writer.
	peerCacheSaveReq chan struct{}
	// peerCacheSaveDelay is how long the writer coalesces save requests.
	peerCacheSaveDelay time.Duration
	// peerCacheWriter tracks the cache writer goroutine and Close's final
	// save, so Close can wait for both before closing the host.
	peerCacheWriter sync.WaitGroup

	// connNotifee watches connections for topic peers. It is registered once
	// per client and removed on Close.
	connNotifee *network.NotifyBundle
	// admission is the host's connection gater; Block and Unblock calls
	// change its rules.
	admission *connAdmission
	// shutdownOnce runs the pre-cancel part of Close exactly once, so a
	// concurrent second Close waits for the final cache save instead of
	// cancelling the context under it.
	shutdownOnce sync.Once
}

// NewClient creates and initializes a new P2P client.
// It automatically starts the client and begins peer discovery.
//
//nolint:gocyclo // Initialization complexity is acceptable for setup function
func NewClient(config Config) (Client, error) {
	if config.Name == "" {
		return nil, ErrNameRequired
	}

	// Use provided logger or default
	clientLogger := getLogger(config.Logger)
	warnIfPubsubUnpatched(clientLogger)

	streamTimeout := peerAddressExchangeSettings(config, clientLogger)
	ctx, cancel := context.WithCancel(context.Background())

	// Validate private key (required)
	if config.PrivateKey == nil {
		cancel()
		return nil, ErrPrivateKeyRequired
	}

	if err := validateValidationConfig(config); err != nil {
		cancel()
		return nil, err
	}

	if err := validateDHTConfig(config); err != nil {
		cancel()
		return nil, err
	}

	// Parsed exactly once here and reused for every consumer - dialing below and
	// the GossipSub direct-peer set. Parsing StaticPeers again would resolve
	// dnsaddr entries via an uncancellable DNS lookup a second time, and could
	// disagree with the first resolution. The publisher allowlist deliberately
	// does not consume this: it reads the raw config strings instead, so that no
	// DNS answer can add a publisher - see newPeerAllowlist.
	staticPeers := parsePeerMultiaddrs(config.StaticPeers, clientLogger)

	allowlist, err := resolveAllowlist(config, clientLogger, cancel)
	if err != nil {
		return nil, err
	}

	// Build host options
	hostOpts, admission, err := buildHostOptions(config, clientLogger, cancel)
	if err != nil {
		return nil, err
	}

	bootstrapPeers, relayPeers := getBootstrapAndRelayPeers(config, clientLogger)

	// Create and setup libp2p host
	h, err := createHost(ctx, hostOpts, config, relayPeers, clientLogger, cancel)
	if err != nil {
		return nil, err
	}

	if config.providerStore == nil {
		config.providerStore = newProviderRecordStore(config.DHTMaxProviderRecords, config.DHTMaxProviderRecordsPerPeer)
	}

	// Set up DHT (unless mode is "off")
	kadDHT, err := initDHT(ctx, h, config, bootstrapPeers, clientLogger, cancel)
	if err != nil {
		return nil, err
	}

	// Connect to bootstrap peers (which are also used as relay peers).
	connectToManagedPeers(ctx, h, bootstrapPeerKind, bootstrapPeers, clientLogger)

	// Static peers are dialed independently of bootstrap. Unlike bootstrap
	// peers they aren't fed into the DHT or used as relays - they're just
	// persistent direct connections we want to keep alive.
	if len(staticPeers) > 0 {
		clientLogger.Infof("Configured %d static peer(s)", len(staticPeers))
		connectToManagedPeers(ctx, h, staticPeerKind, staticPeers, clientLogger)
	}

	loadAndConnectCachedPeers(ctx, h, config, clientLogger)

	// Create pubsub. Peer exchange is on by default; peer scoring (Sybil defence)
	// is applied when configured. See buildPubSubOptions / EnablePeerScoring.
	psOpts, err := buildPubSubOptions(config, allowlist, staticPeers, clientLogger)
	if err != nil {
		_ = h.Close()
		cancel()
		return nil, fmt.Errorf("invalid pubsub configuration: %w", err)
	}

	ps, err := pubsub.NewGossipSub(ctx, h, psOpts...)
	if err != nil {
		_ = h.Close()
		cancel()
		return nil, fmt.Errorf("failed to create pubsub: %w", err)
	}

	if err := registerTopicValidators(ps, config, allowlist, clientLogger); err != nil {
		_ = h.Close()
		cancel()
		return nil, err
	}

	// Set up mDNS discovery (only if explicitly enabled)
	mdnsService := startMDNS(ctx, h, config, clientLogger)

	var routingDiscovery *drouting.RoutingDiscovery
	if kadDHT != nil {
		routingDiscovery = drouting.NewRoutingDiscovery(kadDHT)
	}

	c := &client{
		config:               config,
		host:                 h,
		dht:                  kadDHT,
		pubsub:               ps,
		topics:               make(map[string]*pubsub.Topic),
		subs:                 make(map[string]*pubsub.Subscription),
		peerTracker:          newPeerTracker(),
		ctx:                  ctx,
		cancel:               cancel,
		mdnsService:          mdnsService,
		logger:               clientLogger,
		routingDiscovery:     routingDiscovery,
		discoverNow:          make(chan struct{}, 1),
		peerDiscoveryTimeout: defaultPeerDiscoveryTimeout,

		peerAddrStreamTimeout: streamTimeout,
		peerAddrLimiter:       newPeerAddressLimiter(),
		addrLookupsInFlight:   make(map[peer.ID]struct{}),

		peerCacheSaveReq:   make(chan struct{}, 1),
		peerCacheSaveDelay: peerCacheSaveInterval,

		admission: admission,
	}
	if config.peerCacheSaveInterval > 0 {
		c.peerCacheSaveDelay = config.peerCacheSaveInterval
	}
	if config.PeerCacheFile != "" {
		c.peerCacheWriter.Add(1)
		go c.runPeerCacheWriter(ctx)
	}
	c.peerTracker.isConnected = func(id peer.ID) bool {
		return h.Network().Connectedness(id) == network.Connected
	}

	c.connNotifee = &network.NotifyBundle{
		ConnectedF: func(_ network.Network, conn network.Conn) {
			if c.closeIfRefused(conn) {
				return
			}
			go c.onConnected(conn)
		},
		DisconnectedF: func(_ network.Network, conn network.Conn) { go c.onDisconnected(conn) },
	}
	h.Network().Notify(c.connNotifee)

	// Set up peer address request/response protocol handler
	// This allows other peers to request addresses from us (useful for DHT-off clients)
	h.SetStreamHandler(protocol.ID(peerAddressRequestProtocol), c.handlePeerAddressRequest)
	h.SetStreamHandler(protocol.ID(peerAddressRequestProtocolV2), c.handlePeerAddressRequest)
	clientLogger.Infof("Peer address request protocol handler installed")

	// Always maintain bootstrap peer connections - ensures reconnection after
	// simultaneous restarts where the initial one-shot bootstrap dial fails.
	go c.maintainPeerSet(ctx, bootstrapPeerKind, bootstrapPeers)

	// Same idea for static peers, when configured.
	if len(staticPeers) > 0 {
		go c.maintainPeerSet(ctx, staticPeerKind, staticPeers)
	}

	// Start DHT discovery (only if DHT is enabled)
	if kadDHT != nil {
		go c.waitForDHTAndAdvertise(ctx, routingDiscovery)
		go c.discoverPeers(ctx, routingDiscovery, true)
	} else {
		clientLogger.Infof("Skipping DHT discovery - peer discovery will happen via GossipSub topic mesh only")
		clientLogger.Infof("Topic peer exchange enabled - will attempt direct connections to discovered peers")
		// Periodically check for new peer addresses learned via PX
		go c.attemptDirectConnectionsToTopicPeers(ctx)
	}

	return c, nil
}

func getBootstrapAndRelayPeers(config Config, clientLogger logger) ([]peer.AddrInfo, []peer.AddrInfo) {
	bootstrapPeers := selectBootstrapPeers(config, clientLogger, testing.Testing())

	// Use the same bootstrap peers as relay peers
	clientLogger.Infof("Using bootstrap peers as relay peers")
	return bootstrapPeers, bootstrapPeers
}

// selectBootstrapPeers picks the bootstrap peers from the configuration. testMode
// is split out from testing.Testing() so the non-test paths can be unit tested.
func selectBootstrapPeers(config Config, clientLogger logger, testMode bool) []peer.AddrInfo {
	switch {
	case testMode:
		// Test mode: empty list for fast, isolated tests
		clientLogger.Infof("Test mode detected - using no bootstrap peers (isolated mode)")
		return []peer.AddrInfo{}
	case len(config.BootstrapPeers) > 0:
		// Custom bootstrap peers provided - use them
		bootstrapPeers := parsePeerMultiaddrs(config.BootstrapPeers, clientLogger)
		clientLogger.Infof("Using %d custom bootstrap peer(s)", len(bootstrapPeers))
		return bootstrapPeers
	case config.DisableDefaultBootstrapPeers:
		// Private network: never fall back to the public IPFS bootstrap peers
		clientLogger.Infof("No bootstrap peers configured and default IPFS bootstrap peers disabled")
		return []peer.AddrInfo{}
	default:
		// No custom peers - use default IPFS bootstrap peers
		bootstrapPeers := dht.GetDefaultBootstrapPeerAddrInfos()
		clientLogger.Infof("Using %d default IPFS bootstrap peers", len(bootstrapPeers))
		if prefix := dhtProtocolPrefix(config); dhtEnabled(config) && prefix != dht.DefaultPrefix {
			clientLogger.Warnf("The default IPFS bootstrap peers do not speak the %s DHT, so DHT discovery will find nobody through them; set BootstrapPeers to servers on that DHT", prefix)
		}
		return bootstrapPeers
	}
}

// Helper functions for NewClient

// peerAddressExchangeSettings warns when the configured name would be altered
// by receivers and returns the peer-address stream deadline to use.
func peerAddressExchangeSettings(config Config, log logger) time.Duration {
	if seen := sanitizePeerName(config.Name); seen != config.Name {
		log.Warnf("Config.Name %q will be seen by peers as %q (names are limited to %d printable bytes)", config.Name, seen, maxPeerNameLen)
	}
	if config.peerAddressStreamTimeout > 0 {
		return config.peerAddressStreamTimeout
	}
	return peerAddressStreamTimeout
}

func getLogger(configLogger logger) logger {
	if configLogger == nil {
		l := &DefaultLogger{}
		l.Debugf("Using default logger")
		return l
	}
	return configLogger
}

// resolveAllowlist derives the node's own peer ID up front: the allowlist must
// contain it, and building the allowlist here means an invalid entry fails
// before a host is created.
func resolveAllowlist(config Config, log logger, cancel context.CancelFunc) (*peerAllowlist, error) {
	selfID, err := peer.IDFromPrivateKey(config.PrivateKey)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("failed to derive peer ID from private key: %w", err)
	}

	allowlist, err := newPeerAllowlist(config, selfID, log)
	if err != nil {
		cancel()
		return nil, err
	}

	return allowlist, nil
}

// buildHostOptions returns the libp2p options for the host and the connection
// gater they install, which the client keeps for its Block and Unblock calls.
func buildHostOptions(config Config, log logger, cancel context.CancelFunc) ([]libp2p.Option, *connAdmission, error) {
	hostOpts := []libp2p.Option{libp2p.Identity(config.PrivateKey)}

	// Explicitly configure only TCP transport to prevent WebRTC's mDNS usage
	// WebRTC transport uses mDNS (port 5353) for ICE candidate discovery
	// By only enabling TCP, we avoid any unwanted mDNS traffic
	hostOpts = append(hostOpts, libp2p.Transport(tcp.NewTCPTransport))
	log.Infof("Configured TCP-only transport (WebRTC disabled to prevent mDNS)")

	// Configure connection manager to limit total connections
	minConns, maxConns, gracePeriod := connManagerSettings(config)

	connMgr, err := connmgr.NewConnManager(
		minConns,
		maxConns,
		connmgr.WithGracePeriod(gracePeriod),
	)
	if err != nil {
		cancel()
		return nil, nil, fmt.Errorf("failed to create connection manager: %w", err)
	}

	hostOpts = append(hostOpts, libp2p.ConnectionManager(connMgr))
	log.Infof("Connection manager configured: min=%d, max=%d, grace=%v", minConns, maxConns, gracePeriod)

	// One connection gater on every host: it carries the caller's Block rules
	// and, unless AllowPrivateIPs is set, the built-in private-range blocks.
	// A caller-supplied ConnectionGater is consulted after it.
	admission, err := newConnAdmission(config.AllowPrivateIPs)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	hostOpts = append(hostOpts, libp2p.ConnectionGater(hostGater(admission, config.ConnectionGater, log)))
	if !config.AllowPrivateIPs {
		log.Infof("Private IP connection gater enabled (blocking RFC1918 and local addresses)")
	}

	// Configure announce addresses if provided (useful for K8s)
	if len(config.AnnounceAddrs) > 0 {
		announceAddrs := make([]multiaddr.Multiaddr, 0, len(config.AnnounceAddrs))
		for _, addrStr := range config.AnnounceAddrs {
			maddr, err := multiaddr.NewMultiaddr(addrStr)
			if err != nil {
				cancel()
				return nil, nil, fmt.Errorf("invalid announce address %s: %w", addrStr, err)
			}
			announceAddrs = append(announceAddrs, maddr)
		}

		hostOpts = append(hostOpts, libp2p.AddrsFactory(func([]multiaddr.Multiaddr) []multiaddr.Multiaddr {
			return announceAddrs
		}))
		log.Infof("Using custom announce addresses: %v", config.AnnounceAddrs)
	}

	// Built last: the resource manager starts a background goroutine, so no
	// error return may follow it here. No options means go-libp2p's default.
	rcmgrOpts, rcmgrErr := resourceManagerOptions(config.ResourceLimits, maxConns)
	if rcmgrErr != nil {
		cancel()
		return nil, nil, rcmgrErr
	}

	return append(hostOpts, rcmgrOpts...), admission, nil
}

// connManagerSettings returns the connection manager's low and high water
// marks and grace period, with defaults applied for unset values.
func connManagerSettings(config Config) (minConns, maxConns int, gracePeriod time.Duration) {
	maxConns = config.MaxConnections
	if maxConns == 0 {
		maxConns = 35 // Default high water mark
	}
	minConns = config.MinConnections
	if minConns == 0 {
		minConns = 25 // Default low water mark
	}
	gracePeriod = config.ConnectionGracePeriod
	if gracePeriod == 0 {
		gracePeriod = 20 * time.Second // Default grace period
	}

	return minConns, maxConns, gracePeriod
}

func createHost(_ context.Context, hostOpts []libp2p.Option, config Config, relayPeers []peer.AddrInfo, log logger, cancel context.CancelFunc) (host.Host, error) {
	hostOpts = append(
		hostOpts,
		libp2p.ListenAddrStrings(
			fmt.Sprintf("/ip4/0.0.0.0/tcp/%d", config.Port),
			fmt.Sprintf("/ip6/::/tcp/%d", config.Port),
		),
	)

	// Enable NAT features only if explicitly enabled
	// UPnP/NAT-PMP scans the local gateway which triggers network scanning alerts
	if config.EnableNAT {
		hostOpts = append(
			hostOpts,
			libp2p.NATPortMap(),
			libp2p.EnableNATService(),
			libp2p.EnableHolePunching(),
		)
		log.Infof("UPnP/NAT-PMP enabled (will scan local gateway for port mapping)")
	} else {
		log.Infof("UPnP/NAT-PMP disabled (production safe default)")
	}

	hostOpts = append(
		hostOpts,
		libp2p.EnableRelay(),
		libp2p.EnableAutoRelayWithStaticRelays(relayPeers),
	)

	if config.ProtocolVersion != "" {
		hostOpts = append(hostOpts, libp2p.ProtocolVersion(config.ProtocolVersion))
	}

	h, err := libp2p.New(hostOpts...)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("failed to create host: %w", err)
	}

	log.Infof("P2P Client created. ID: %s", h.ID())
	log.Infof("Listening on: %v", h.Addrs())
	logSystemLimits(h.Network().ResourceManager(), log)
	return h, nil
}

// validateDHTConfig rejects DHT settings NewClient cannot use, whatever the
// DHT mode is.
func validateDHTConfig(config Config) error {
	if p := config.DHTProtocolPrefix; p != "" &&
		(!strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/") || strings.Contains(p, "//") || strings.ContainsFunc(p, unicode.IsSpace)) {
		return fmt.Errorf("%w: %q", ErrInvalidDHTProtocolPrefix, p)
	}

	if n := config.DHTMaxProviderRecords; n < 0 {
		return fmt.Errorf("%w: DHTMaxProviderRecords is %d", ErrInvalidDHTProviderLimit, n)
	}

	if n := config.DHTMaxProviderRecordsPerPeer; n < 0 {
		return fmt.Errorf("%w: DHTMaxProviderRecordsPerPeer is %d", ErrInvalidDHTProviderLimit, n)
	}

	return nil
}

// dhtEnabled reports whether DHTMode asks for a DHT at all.
func dhtEnabled(config Config) bool {
	return config.DHTMode != "off"
}

// dhtProtocolPrefix returns the configured DHT protocol prefix or the default.
func dhtProtocolPrefix(config Config) protocol.ID {
	return protocol.ID(cmp.Or(config.DHTProtocolPrefix, DefaultDHTProtocolPrefix))
}

// initDHT sets up the DHT unless DHTMode is "off", in which case it returns
// a nil DHT and no error.
func initDHT(ctx context.Context, h host.Host, config Config, bootstrapPeers []peer.AddrInfo, log logger, cancel context.CancelFunc) (*dht.IpfsDHT, error) {
	if !dhtEnabled(config) {
		log.Infof("DHT mode: off (topic-only network, no DHT peer discovery)")
		//nolint:nilnil // nil DHT with nil error is the valid "DHT disabled" result, mirroring the pre-extraction NewClient behaviour.
		return nil, nil
	}

	return setupDHT(ctx, h, config, bootstrapPeers, log, cancel)
}

func setupDHT(ctx context.Context, h host.Host, config Config, bootstrapPeers []peer.AddrInfo, log logger, cancel context.CancelFunc) (*dht.IpfsDHT, error) {
	// Determine DHT mode (default to server)
	mode := dht.ModeServer
	if config.DHTMode == "client" {
		mode = dht.ModeClient
		log.Infof("DHT mode: client (advertises and queries, stores no records for other peers)")
	} else {
		log.Infof("DHT mode: server (will advertise and store provider records)")
	}

	prefix := dhtProtocolPrefix(config)
	log.Infof("DHT protocol: %s/kad/1.0.0", prefix)

	// Build DHT options
	dhtOpts := []dht.Option{
		dht.Mode(mode),
		dht.BootstrapPeers(bootstrapPeers...),
		dht.ProtocolPrefix(prefix),
		// Limits how many provider records are held; kad-dht's default is a map
		// without limits.
		dht.ProviderDatastore(config.providerStore),
	}

	// This library never uses DHT value records, and kad-dht keeps them in
	// another map without limits that any peer can write to. It does not allow
	// them to be turned off on "/ipfs".
	if prefix != dht.DefaultPrefix {
		dhtOpts = append(dhtOpts, dht.DisableValues())
	}

	// Custom ProviderStore implementations cannot be injected; the DHT always
	// runs the built-in provider manager, configured via ProviderManagerOpts.
	// That option replaces the whole list, so every manager option goes into one
	// call.
	managerOpts := []records.Option{records.Cache(noProviderCache{})}
	if mode == dht.ModeServer && config.DHTCleanupInterval > 0 {
		log.Infof("Configuring DHT cleanup interval: %v", config.DHTCleanupInterval)
		managerOpts = append(managerOpts, records.CleanupInterval(config.DHTCleanupInterval))
	}

	dhtOpts = append(dhtOpts, dht.ProviderManagerOpts(managerOpts...))

	kadDHT, err := dht.New(h, dhtOpts...)
	if err != nil {
		_ = h.Close()
		cancel()
		return nil, fmt.Errorf("failed to create DHT: %w", err)
	}

	if bootstrapErr := kadDHT.Bootstrap(ctx); bootstrapErr != nil {
		_ = h.Close()
		cancel()
		return nil, fmt.Errorf("failed to bootstrap DHT: %w", bootstrapErr)
	}

	return kadDHT, nil
}

// startMDNS starts mDNS discovery when explicitly enabled, returning the
// running service, or nil when discovery is disabled.
func startMDNS(ctx context.Context, h host.Host, config Config, log logger) mdns.Service {
	if !config.EnableMDNS {
		log.Infof("mDNS discovery disabled (production safe default)")
		return nil
	}

	mdnsService := mdns.NewMdnsService(h, "", &discoveryNotifee{h: h, ctx: ctx, logger: log})
	if err := mdnsService.Start(); err != nil {
		log.Errorf("mDNS failed to start: %v", err)
	} else {
		log.Infof("mDNS discovery started")
	}

	return mdnsService
}

// parsePeerMultiaddrs is a shared helper to parse bootstrap peer multiaddr strings.
// Supports /dnsaddr/ multiaddrs which are resolved via DNS TXT records at _dnsaddr.<domain>.
func parsePeerMultiaddrs(peerConfigs []string, log logger) []peer.AddrInfo {
	if len(peerConfigs) == 0 {
		return nil
	}

	peers := make([]peer.AddrInfo, 0, len(peerConfigs))
	for _, peerStr := range peerConfigs {
		maddr, err := multiaddr.NewMultiaddr(peerStr)
		if err != nil {
			log.Errorf("Invalid bootstrap address %s: %v (hint: use /dns4/ for hostnames, /ip4/ for IP addresses, /dnsaddr/ for DNS-based discovery)", peerStr, err)
			continue
		}

		// Resolve /dnsaddr/ multiaddrs via DNS TXT records
		if isDNSAddr(maddr) {
			resolved, resolveErr := madns.DefaultResolver.Resolve(context.Background(), maddr)
			if resolveErr != nil {
				log.Errorf("Failed to resolve dnsaddr %s: %v", peerStr, resolveErr)
				continue
			}
			log.Infof("Resolved dnsaddr %s to %d peer(s)", peerStr, len(resolved))
			for _, raddr := range resolved {
				addrInfo, addrErr := peer.AddrInfoFromP2pAddr(raddr)
				if addrErr != nil {
					log.Errorf("Invalid resolved peer address %s: %v", raddr, addrErr)
					continue
				}
				peers = append(peers, *addrInfo)
			}
			continue
		}

		addrInfo, err := peer.AddrInfoFromP2pAddr(maddr)
		if err != nil {
			log.Errorf("Invalid bootstrap peer info %s: %v", peerStr, err)
			continue
		}
		peers = append(peers, *addrInfo)
	}

	return peers
}

// isDNSAddr checks if a multiaddr starts with a /dnsaddr/ component
func isDNSAddr(maddr multiaddr.Multiaddr) bool {
	first, _ := multiaddr.SplitFirst(maddr)
	return first != nil && first.Protocol().Code == multiaddr.P_DNSADDR
}

// peerSetKind identifies which managed peer pool a log line refers to. Both
// bootstrap and static peers go through the same connect/maintain code paths
// (one-shot dial on startup, persistent reconnect loop); the kind is only used
// to keep log output distinguishable.
const (
	bootstrapPeerKind = "bootstrap"
	staticPeerKind    = "static"
)

// connectToManagedPeers dials every peer in the list, fire-and-forget. Used
// for both bootstrap and static peer pools at client startup. The persistent
// reconnect loop is started separately by maintainPeerSet.
func connectToManagedPeers(ctx context.Context, h host.Host, kind string, peers []peer.AddrInfo, log logger) {
	for _, peerInfo := range peers {
		go func(pi peer.AddrInfo) {
			if connectErr := h.Connect(ctx, pi); connectErr != nil {
				log.Warnf("Failed to connect to %s peer %s (%v): %v", kind, pi.ID.String()[:16], pi.Addrs, connectErr)
			} else {
				log.Infof("Connected to %s peer: %s", kind, pi.ID.String())
			}
		}(peerInfo)
	}
}

// peerCacheTTL returns Config.PeerCacheTTL, or defaultPeerCacheTTL when unset.
func peerCacheTTL(config Config) time.Duration {
	if config.PeerCacheTTL == 0 {
		return defaultPeerCacheTTL
	}
	return config.PeerCacheTTL
}

func loadAndConnectCachedPeers(ctx context.Context, h host.Host, config Config, log logger) {
	if config.PeerCacheFile == "" {
		return
	}

	removeLeftoverTempFiles(config.PeerCacheFile, log)

	cachedPeers := loadPeerCache(config.PeerCacheFile, peerCacheTTL(config), log)
	if len(cachedPeers) > 0 {
		log.Infof("Connecting to %d cached peers...", len(cachedPeers))
		connectToCachedPeers(ctx, h, cachedPeers, log)
	}
}

// Subscribe subscribes to a topic and returns a channel that will receive messages.
// The returned channel is closed when the client is closed (or, if the client
// is already closed, immediately). The channel is owned by the reader
// goroutine started here: it is the only code that closes it, and it does so
// only after it has stopped sending, so a consumer ranging over the channel
// terminates cleanly and a send-on-closed-channel panic is impossible.
func (c *client) Subscribe(topic string) <-chan Message {
	msgChan := make(chan Message, 100)

	c.logger.Debugf("Subscribing to topic: %s", topic)

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		c.logger.Warnf("Subscribe to topic %s after Close: returning closed channel", topic)
		close(msgChan)
		return msgChan
	}
	c.readers.Add(1)
	c.mu.Unlock()

	go func() {
		defer c.readers.Done()
		defer close(msgChan)

		// Join or get existing topic
		t, err := c.joinedTopic(topic)
		if err != nil {
			c.logger.Errorf("Failed to join topic %s: %v", topic, err)
			return
		}

		// Subscribe to topic
		sub, err := t.Subscribe()
		if err != nil {
			c.logger.Errorf("Failed to subscribe to topic %s: %v", topic, err)
			return
		}

		c.mu.Lock()
		c.subs[topic] = sub
		c.mu.Unlock()

		// Trigger immediate discovery for the new topic
		select {
		case c.discoverNow <- struct{}{}:
		default:
		}

		// Start receiving messages
		c.receiveMessages(sub, t, msgChan)
	}()

	return msgChan
}

// Publish publishes a message to the specified topic.
func (c *client) Publish(ctx context.Context, topic string, data []byte) error {
	t, err := c.joinedTopic(topic)
	if err != nil {
		return fmt.Errorf("failed to join topic: %w", err)
	}

	// Send the name as receivers keep it: sanitizing bounds its encoded size,
	// so it cannot push a payload over a peer's topic validator limit.
	msgBytes, err := json.Marshal(envelope{Name: sanitizePeerName(c.config.Name), Data: data})
	if err != nil {
		return fmt.Errorf("failed to marshal message: %w", err)
	}

	return t.Publish(ctx, msgBytes)
}

// GetPeers returns the tracked authors of messages on joined topics; see
// Client.GetPeers.
func (c *client) GetPeers() []PeerInfo {
	allTopicPeers := c.peerTracker.getAllTopicPeers()
	peers := make([]PeerInfo, 0, len(allTopicPeers))

	for _, peerID := range allTopicPeers {
		peers = append(peers, PeerInfo{
			ID:    peerID.String(),
			Name:  c.peerTracker.getName(peerID),
			Addrs: remoteAddrs(c.host.Network().ConnsToPeer(peerID)),
		})
	}

	return peers
}

// TopicPeers returns the IDs of the peers gossipsub currently has in topic, or
// nil if this client has not joined it.
func (c *client) TopicPeers(topic string) []string {
	c.mu.RLock()
	t, ok := c.topics[topic]
	c.mu.RUnlock()

	if !ok {
		return nil
	}

	ids := t.ListPeers()
	out := make([]string, 0, len(ids))

	for _, id := range ids {
		out = append(out, id.String())
	}

	return out
}

// PeerAddrs returns the remote multiaddrs of the open connections to peerID;
// see Client.PeerAddrs.
func (c *client) PeerAddrs(peerID string) []string {
	id, err := peer.Decode(peerID)
	if err != nil {
		return nil
	}
	conns := c.host.Network().ConnsToPeer(id)
	if len(conns) == 0 {
		return nil
	}
	return remoteAddrs(conns)
}

// remoteAddrs returns the remote multiaddr of each connection, in order. The
// result is never nil, so GetPeers reports a peer without connections as
// "Addrs": [].
func remoteAddrs(conns []network.Conn) []string {
	addrs := make([]string, 0, len(conns))
	for _, conn := range conns {
		addrs = append(addrs, conn.RemoteMultiaddr().String())
	}
	return addrs
}

// GetID returns this peer's ID as a string.
func (c *client) GetID() string {
	return c.host.ID().String()
}

// closeReadersWait bounds how long Close waits for subscription readers to
// exit before tearing down the host regardless. It sits inside the overall
// closeTimeout so the host teardown still gets a share of the budget.
const (
	closeReadersWait = 1 * time.Second
	closeTimeout     = 2 * time.Second
)

// Close shuts down the client and releases all resources.
//
// Shutdown order matters: the producers (subscription readers) are stopped
// first and the consumer-facing channels are closed by those readers as they
// exit. Cancelling the client context unblocks every reader parked in
// Subscription.Next (which selects on that context) or in a channel send;
// Close then waits for them before closing topics and the host, so a reader
// that just pulled a buffered message can never race a close of the channel
// it is about to send on. Safe to call more than once.
func (c *client) Close() error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()

	c.shutdownOnce.Do(func() {
		c.host.Network().StopNotify(c.connNotifee)
		c.flushPeerCache()
	})

	c.cancel()

	done := make(chan struct{})
	go func() {
		c.mu.Lock()
		// Best-effort subscription cleanup. Readers are already unblocked by
		// the context cancellation above (pubsub subscriptions share the
		// client context, so Cancel is a no-op at this point); this only
		// matters if pubsub ever stops deriving from it.
		for _, sub := range c.subs {
			sub.Cancel()
		}
		c.mu.Unlock()

		// Wait for every reader to exit, each closing its own channel on the
		// way out, and for the peer cache savers, so they do not save into a
		// closed host. Bounded so a reader or a saver stuck in a blocking user
		// logger cannot hold the listening sockets open past the shutdown
		// budget: after the wait budget the host is torn down anyway, and a
		// stuck saver may still finish its write after Close returns.
		readersDone := make(chan struct{})
		go func() {
			c.readers.Wait()
			c.peerCacheWriter.Wait()
			close(readersDone)
		}()
		select {
		case <-readersDone:
		case <-time.After(closeReadersWait):
			c.logger.Warnf("Subscription readers or peer cache writer did not exit within %s, tearing down host anyway", closeReadersWait)
		}

		c.mu.Lock()
		// Close all topics
		for _, topic := range c.topics {
			_ = topic.Close()
		}
		c.mu.Unlock()

		// Close services
		if c.mdnsService != nil {
			_ = c.mdnsService.Close()
		}
		if c.dht != nil {
			_ = c.dht.Close()
		}
		_ = c.host.Close()
		close(done)
	}()

	select {
	case <-done:
		return nil
	case <-time.After(closeTimeout):
		c.logger.Warnf("Clean shutdown timed out, forcing exit")
		return nil
	}
}

// Connect connects to a peer using a multiaddr string.
// This bypasses the bootstrap peer mechanism and directly connects to the specified peer.
func (c *client) Connect(ctx context.Context, peerMultiaddr string) error {
	maddr, err := multiaddr.NewMultiaddr(peerMultiaddr)
	if err != nil {
		return fmt.Errorf("invalid multiaddr %s: %w", peerMultiaddr, err)
	}

	addrInfo, err := peer.AddrInfoFromP2pAddr(maddr)
	if err != nil {
		return fmt.Errorf("invalid peer address %s: %w", peerMultiaddr, err)
	}

	if addrInfo.ID == c.host.ID() {
		return nil // skip self
	}

	if err := c.host.Connect(ctx, *addrInfo); err != nil {
		return fmt.Errorf("failed to connect to peer %s: %w", addrInfo.ID.String(), err)
	}

	c.logger.Infof("Connected to static peer: %s", addrInfo.ID.String())
	return nil
}

// Internal methods

// waitForDHTAndAdvertise advertises the subscribed topics once the DHT has a
// peer. On a DHT of one's own the first peer can arrive long after startup, so
// it waits for as long as the client runs, and logs once if that takes more
// than 10s. From then on it advertises them again at every readvertise interval:
// a record is lost when a DHT server evicts it, restarts or finds it expired.
func (c *client) waitForDHTAndAdvertise(ctx context.Context, routingDiscovery *drouting.RoutingDiscovery) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	// time.After delivers once, so the line below is logged once.
	slow := time.After(10 * time.Second)

	for {
		select {
		case <-ctx.Done():
			return
		case <-slow:
			if c.config.EnableMDNS {
				c.logger.Infof("No DHT peers after 10s, still waiting - relying on mDNS and peer cache meanwhile")
			} else {
				c.logger.Infof("No DHT peers after 10s, still waiting - relying on peer cache meanwhile")
			}
		case <-ticker.C:
			if c.dht != nil && len(c.dht.RoutingTable().ListPeers()) > 0 {
				c.advertiseTopics(ctx, routingDiscovery)
				c.readvertiseTopics(ctx, routingDiscovery)
				return
			}
		}
	}
}

// readvertiseTopics advertises the joined topics at every readvertise interval
// until ctx is done.
func (c *client) readvertiseTopics(ctx context.Context, routingDiscovery *drouting.RoutingDiscovery) {
	ticker := time.NewTicker(cmp.Or(c.config.dhtReadvertiseInterval, defaultDHTReadvertiseInterval))
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.advertiseTopics(ctx, routingDiscovery)
		}
	}
}

func (c *client) advertiseTopics(ctx context.Context, routingDiscovery *drouting.RoutingDiscovery) {
	c.mu.RLock()
	topicsCopy := make([]string, 0, len(c.topics))
	for topic := range c.topics {
		topicsCopy = append(topicsCopy, topic)
	}
	c.mu.RUnlock()

	for _, topic := range topicsCopy {
		if _, err := routingDiscovery.Advertise(ctx, topic); err != nil {
			c.logger.Warnf("Failed to advertise topic %s: %v", topic, err)
		} else {
			c.logger.Infof("Announcing presence on DHT for topic: %s", topic)
		}
	}
}

func (c *client) discoverPeers(ctx context.Context, routingDiscovery *drouting.RoutingDiscovery, runImmediately bool) {
	// Run discovery immediately on startup if requested
	if runImmediately {
		// Small delay to allow topics to be joined
		time.Sleep(1 * time.Second)
		c.findAndConnectPeers(ctx, routingDiscovery)
	}

	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-c.discoverNow:
			c.advertiseTopics(ctx, routingDiscovery)
			c.findAndConnectPeers(ctx, routingDiscovery)
		case <-ticker.C:
			c.findAndConnectPeers(ctx, routingDiscovery)
		}
	}
}

func (c *client) findAndConnectPeers(ctx context.Context, routingDiscovery *drouting.RoutingDiscovery) {
	c.mu.RLock()
	topicsCopy := make([]string, 0, len(c.topics))
	for topic := range c.topics {
		topicsCopy = append(topicsCopy, topic)
	}
	c.mu.RUnlock()

	timeout := c.peerDiscoveryTimeout
	if timeout <= 0 {
		timeout = defaultPeerDiscoveryTimeout
	}

	for _, topic := range topicsCopy {
		// kad-dht FindProvidersAsync sends on an unbuffered channel and only
		// abandons that send when ctx is done. The reader gives up at timeout,
		// so the lookup has to share that deadline and be cancelled when the
		// reader returns (including when the channel is closed early). Otherwise
		// a provider found afterwards blocks the query goroutine for the life of
		// the client. connectToDiscoveredPeer still uses the parent ctx, so a
		// dial already in progress is not cut off at this deadline.
		discCtx, cancel := context.WithTimeout(ctx, timeout)
		peerChan, err := routingDiscovery.FindPeers(discCtx, topic)
		if err != nil {
			cancel()
			continue
		}
		go func(discCtx context.Context, cancel context.CancelFunc, peerChan <-chan peer.AddrInfo) {
			defer cancel()
			c.processPeerDiscovery(ctx, discCtx, peerChan)
		}(discCtx, cancel, peerChan)
	}
}

// processPeerDiscovery reads discovered peers until discCtx ends or peerChan
// closes. ctx is the client context and is used for dials.
func (c *client) processPeerDiscovery(ctx, discCtx context.Context, peerChan <-chan peer.AddrInfo) {
	for {
		select {
		case <-discCtx.Done():
			return
		case peerInfo, ok := <-peerChan:
			if !ok {
				return
			}
			c.connectToDiscoveredPeer(ctx, peerInfo)
		}
	}
}

func (c *client) connectToDiscoveredPeer(ctx context.Context, peerInfo peer.AddrInfo) {
	if peerInfo.ID == c.host.ID() || len(peerInfo.Addrs) == 0 {
		return
	}

	// ConnectionGater handles private IP filtering, so just try to connect
	if err := c.host.Connect(ctx, peerInfo); err != nil {
		if c.shouldLogConnectionError(err) {
			c.logger.Debugf("Failed to connect to discovered peer %s: %v", peerInfo.ID.String(), err)
		}
	}
}

func (c *client) shouldLogConnectionError(err error) bool {
	errStr := err.Error()
	ignoredErrors := []string{
		"connection refused",
		"rate limit exceeded",
		"NO_RESERVATION",
		"concurrent active dial",
		"all dials failed",
	}

	for _, ignored := range ignoredErrors {
		if strings.Contains(errStr, ignored) {
			return false
		}
	}
	return true
}

// allConnected reports whether every peer in the list is currently connected.
// Used by the maintenance loop's fast-retry phase to decide when the pool has
// converged so we can drop to steady-state cadence.
func (c *client) allConnected(peers []peer.AddrInfo) bool {
	for _, peerInfo := range peers {
		if c.host.Network().Connectedness(peerInfo.ID) != network.Connected {
			return false
		}
	}
	return true
}

// reconnectDisconnected dials any peer in the list that isn't currently
// connected. The kind argument only feeds log messages.
func (c *client) reconnectDisconnected(ctx context.Context, kind string, peers []peer.AddrInfo) {
	for _, peerInfo := range peers {
		if c.host.Network().Connectedness(peerInfo.ID) != network.Connected {
			c.logger.Infof("%s peer %s disconnected, attempting reconnection", kind, peerInfo.ID.String()[:16])
			go func(pi peer.AddrInfo) {
				if err := c.host.Connect(ctx, pi); err != nil {
					c.logger.Warnf("Failed to reconnect to %s peer %s: %v", kind, pi.ID.String()[:16], err)
				} else {
					c.logger.Infof("Successfully reconnected to %s peer %s", kind, pi.ID.String()[:16])
				}
			}(peerInfo)
		}
	}
}

// maintainPeerSet runs the persistent reconnect loop for a managed peer pool
// (bootstrap or static). It checks every 5 seconds for the first two minutes
// to handle simultaneous restarts where the one-shot startup dial fails before
// the remote is listening, then settles to a 30-second steady-state cadence.
func (c *client) maintainPeerSet(ctx context.Context, kind string, peers []peer.AddrInfo) {
	if len(peers) == 0 {
		c.logger.Debugf("No %s peers to maintain", kind)
		return
	}

	c.logger.Infof("Starting %s peer maintenance for %d peers", kind, len(peers))

	fastTicker := time.NewTicker(5 * time.Second)
	fastPhaseEnd := time.After(2 * time.Minute)

fastLoop:
	for {
		select {
		case <-ctx.Done():
			fastTicker.Stop()
			return
		case <-fastPhaseEnd:
			fastTicker.Stop()
			break fastLoop
		case <-fastTicker.C:
			if c.allConnected(peers) {
				fastTicker.Stop()
				c.logger.Infof("All %s peers connected, switching to maintenance mode", kind)
				break fastLoop
			}
			c.reconnectDisconnected(ctx, kind, peers)
		}
	}

	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			c.logger.Infof("%s peer maintenance stopping", kind)
			return
		case <-ticker.C:
			c.reconnectDisconnected(ctx, kind, peers)
		}
	}
}

// attemptDirectConnectionsToTopicPeers periodically queries connected peers for
// addresses of topic peers we're not directly connected to.
// This implements a simple peer address exchange by asking bootstrap servers for peer info.
func (c *client) attemptDirectConnectionsToTopicPeers(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	// Track when each peer was last asked for so a lookup that failed (every
	// connected peer timed out or knew nothing) is retried after
	// peerAddressRetryInterval instead of being written off for good.
	requested := make(map[peer.ID]time.Time)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.scanTopicPeersForAddresses(requested, time.Now())
		}
	}
}

// scanTopicPeersForAddresses starts a lookup for every topic peer that is not
// directly connected and is due for one, recording the attempt in requested.
// Once maxConcurrentAddrLookups are running the remaining peers are left
// unrequested, so the next scan picks them up.
func (c *client) scanTopicPeersForAddresses(requested map[peer.ID]time.Time, now time.Time) {
	allTopicPeers := c.peerTracker.getAllTopicPeers()
	c.logger.Debugf("Scanning %d topic peers for address discovery", len(allTopicPeers))

	saturated := false
	topicSet := make(map[peer.ID]struct{}, len(allTopicPeers))
	for _, targetPeer := range allTopicPeers {
		topicSet[targetPeer] = struct{}{}

		if saturated {
			continue
		}

		// Skip if already connected directly
		if c.host.Network().Connectedness(targetPeer) == network.Connected {
			continue
		}

		if !shouldRequestPeerAddresses(requested, targetPeer, now) {
			continue
		}

		// Reserve the lookup here rather than in the goroutine, so the cap holds
		// for the lookups this scan starts.
		started, full := c.beginAddrLookup(targetPeer)
		if full {
			saturated = true
			continue
		}
		if !started {
			continue
		}
		requested[targetPeer] = now
		go c.lookupPeerAddresses(targetPeer)
	}

	pruneRequested(requested, topicSet)
}

// shouldRequestPeerAddresses reports whether targetPeer has never been asked
// for, or was last asked for at least peerAddressRetryInterval ago.
func shouldRequestPeerAddresses(requested map[peer.ID]time.Time, targetPeer peer.ID, now time.Time) bool {
	last, ok := requested[targetPeer]
	return !ok || now.Sub(last) >= peerAddressRetryInterval
}

// pruneRequested drops entries for peers no longer on any subscribed topic so
// the map is bounded by the current topic peer set.
func pruneRequested(requested map[peer.ID]time.Time, topicPeers map[peer.ID]struct{}) {
	for id := range requested {
		if _, ok := topicPeers[id]; !ok {
			delete(requested, id)
		}
	}
}

// tryConnectToTopicPeer attempts to establish a direct connection to a topic peer
// using addresses from the peerstore. This is used when DHT is disabled to implement
// a lightweight peer exchange mechanism for topic peers.
//
// This only works for peers whose addresses are already in the peerstore.
// Without DHT, addresses come from:
// - Direct connections (bootstrap peers)
// - Identify protocol exchanges
// - GossipSub Peer Exchange (PX)
// - Peer cache
//
// For best results with DHT disabled, include all known bootstrap servers in BootstrapPeers.
func (c *client) tryConnectToTopicPeer(peerID peer.ID) {
	// Check if we're already connected
	if c.host.Network().Connectedness(peerID) == network.Connected {
		return
	}

	// Get peer addresses from peerstore
	addrs := c.host.Peerstore().Addrs(peerID)

	peerName := c.peerTracker.getName(peerID)
	c.logger.Debugf("Peer %s (%s): %d addresses in peerstore", peerName, peerID.String()[:16], len(addrs))

	if len(addrs) == 0 {
		// No addresses available - this peer is either:
		// 1. Behind NAT with no public address (relay-only)
		// 2. Not in our bootstrap list and not yet discovered via PX
		// Messages still flow via GossipSub relay through connected peers
		c.logger.Debugf("No addresses for peer %s - continuing via relay", peerName)
		return
	}

	// Log the addresses we have
	for i, addr := range addrs {
		c.logger.Debugf("  Address %d: %s", i+1, addr.String())
	}

	// Attempt connection (ConnectionGater will handle private IP filtering)
	peerInfo := peer.AddrInfo{
		ID:    peerID,
		Addrs: addrs,
	}

	if err := c.host.Connect(c.ctx, peerInfo); err != nil {
		if c.shouldLogConnectionError(err) {
			c.logger.Debugf("Failed to establish direct connection to topic peer %s: %v", peerID.String()[:16], err)
		}
	} else {
		c.logger.Infof("Established direct connection to topic peer %s (%s)", c.peerTracker.getName(peerID), peerID.String()[:16])
	}
}

// handleMalformedMessage records a malformed message from a peer, logs a
// debug entry with diagnostic context, and emits a single WARN when the peer
// first crosses the malformed-message threshold. Subsequent messages from
// peers past the threshold should be dropped by the caller via
// peerTracker.shouldSkipMalformed without invoking this helper.
func (c *client) handleMalformedMessage(author peer.ID, topicName string, data []byte, err error) {
	preview := data
	if len(preview) > 128 {
		preview = preview[:128]
	}
	count, justSkipped := c.peerTracker.recordMalformed(author)
	c.logger.Debugf("Malformed message from %s (%s) on topic %s: %v (count=%d, len=%d, preview=%q, hex=%x)",
		c.peerTracker.getName(author), author.String(), topicName, err, count, len(data), preview, preview)
	if justSkipped {
		c.logger.Warnf("Skipping peer %s (%s) on topic %s: %d malformed messages exceeded threshold",
			c.peerTracker.getName(author), author.String(), topicName, count)
	}
}

// recordAuthor records a valid message from author. A connected peer's first
// one qualifies it for the peer cache, so that requests a save.
func (c *client) recordAuthor(author peer.ID) {
	if c.peerTracker.recordMessageFrom(author) && c.host.Network().Connectedness(author) == network.Connected {
		c.requestPeerCacheSave()
	}
}

// joinedTopic returns the joined topic, joining it first if needed. pubsub
// allows one Join per topic, so concurrent callers share one Join. It returns
// ErrClientClosed instead of joining once Close has begun, and nothing enters
// c.topics after c.closed is set.
func (c *client) joinedTopic(name string) (*pubsub.Topic, error) {
	c.mu.RLock()
	t, ok := c.topics[name]
	c.mu.RUnlock()

	if ok {
		return t, nil
	}

	c.joinMu.Lock()
	defer c.joinMu.Unlock()

	// Another caller may have joined while this one waited for joinMu.
	c.mu.RLock()
	t, ok = c.topics[name]
	closed := c.closed
	c.mu.RUnlock()

	if ok {
		return t, nil
	}

	if closed {
		return nil, ErrClientClosed
	}

	// Only joinMu is held across Join, so Close is never blocked behind it.
	t, err := c.pubsub.Join(name)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		// Close may have already closed the topics in c.topics; this one
		// never entered the map, so close it here.
		_ = t.Close()

		return nil, ErrClientClosed
	}

	c.topics[name] = t
	c.mu.Unlock()

	return t, nil
}

func (c *client) receiveMessages(sub *pubsub.Subscription, topic *pubsub.Topic, msgChan chan Message) {
	for {
		msg, err := sub.Next(c.ctx)
		if err != nil {
			// Both ways Next can fail are terminal: the client context is
			// cancelled, or the subscription itself was cancelled, in which
			// case Next keeps returning ErrSubscriptionCancelled immediately.
			// Retrying the latter would spin at 100% CPU and, since Close
			// waits for readers, wedge shutdown.
			if c.ctx.Err() != nil || errors.Is(err, pubsub.ErrSubscriptionCancelled) {
				return
			}
			c.logger.Errorf("Error reading message: %v", err)
			continue
		}

		author := msg.GetFrom()
		if author == c.host.ID() {
			continue
		}

		// Drop messages from peers that have exceeded the malformed threshold.
		if c.peerTracker.shouldSkipMalformed(author) {
			continue
		}

		m, err := envelopeOf(msg)
		if err != nil {
			c.handleMalformedMessage(author, topic.String(), msg.Data, err)
			continue
		}

		// The name is peer-controlled and otherwise bounded only by the pubsub
		// message size; store and surface the sanitized form only.
		name := c.peerTracker.updateName(author, m.Name)
		c.recordAuthor(author)

		// Send to channel
		select {
		case msgChan <- Message{
			Topic:     topic.String(),
			From:      name,
			FromID:    author.String(),
			Data:      m.Data,
			Timestamp: time.Now(),
		}:
		case <-c.ctx.Done():
			return
		}
	}
}

// topicPeerConnectDelay is how long after a connection opens the client checks
// whether the remote is a topic peer, giving it time to announce subscriptions.
const topicPeerConnectDelay = 500 * time.Millisecond

// onConnected logs a new connection to a topic peer and requests a peer cache
// save. Connection-manager protection is left to gossipsub, which protects
// mesh and direct peers and tags peers by the messages they deliver; a tag for
// merely announcing a subscription would rank any Sybil above an operator's
// outbound peers.
func (c *client) onConnected(conn network.Conn) {
	select {
	case <-time.After(topicPeerConnectDelay):
	case <-c.ctx.Done():
		return
	}

	peerID := conn.RemotePeer()
	if !c.isTopicPeer(peerID) {
		return
	}
	c.logger.Infof("[CONNECTED] Topic peer %s [%s] %s", peerID.String(), c.peerTracker.getName(peerID), conn.RemoteMultiaddr())
	c.requestPeerCacheSave()
}

// onDisconnected logs the loss of the last connection to a topic peer. It runs
// on its own goroutine: libp2p delivers connection events from one loop, and
// the ListPeers round trips here must not hold it up.
func (c *client) onDisconnected(conn network.Conn) {
	peerID := conn.RemotePeer()
	if c.host.Network().Connectedness(peerID) == network.Connected || !c.isTopicPeer(peerID) {
		return
	}
	c.logger.Infof("[DISCONNECTED] Lost connection to topic peer %s", peerID.String()[:16])
}

// isTopicPeer reports whether peerID is subscribed to any topic this client
// has joined.
func (c *client) isTopicPeer(peerID peer.ID) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, t := range c.topics {
		if slices.Contains(t.ListPeers(), peerID) {
			return true
		}
	}
	return false
}

// flushPeerCache saves the peer cache on Close, so a save the writer was still
// coalescing is not lost. It must run before the client context is cancelled:
// Topic.ListPeers goes through the pubsub event loop, which stops on cancel.
// The wait is bounded so a wedged event loop cannot stall shutdown.
func (c *client) flushPeerCache() {
	if c.config.PeerCacheFile == "" {
		return
	}
	saved := make(chan struct{})
	c.peerCacheWriter.Add(1)
	go func() {
		defer c.peerCacheWriter.Done()
		defer close(saved)
		c.savePeerCache()
	}()
	select {
	case <-saved:
	case <-time.After(closeReadersWait):
		c.logger.Warnf("Peer cache save did not finish within %s, closing anyway", closeReadersWait)
	}
}

// requestPeerCacheSave asks the cache writer to save the peer cache. It never
// blocks; requests made while one is pending coalesce into it.
func (c *client) requestPeerCacheSave() {
	select {
	case c.peerCacheSaveReq <- struct{}{}:
	default:
	}
}

// runPeerCacheWriter is the only goroutine that saves the peer cache while the
// client runs. It waits peerCacheSaveDelay after a request before saving, so
// connection churn costs at most one write per interval.
func (c *client) runPeerCacheWriter(ctx context.Context) {
	defer c.peerCacheWriter.Done()
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.peerCacheSaveReq:
		}

		timer := time.NewTimer(c.peerCacheSaveDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}

		// The save below covers any request made while waiting.
		select {
		case <-c.peerCacheSaveReq:
		default:
		}
		c.savePeerCache()
	}
}

// savePeerCache merges the connected topic peers that have sent a valid
// message into the cache file. Announcing a subscription alone is free, so it
// does not earn a place in the cache.
// Entries for peers not connected now are kept until they are older than the
// cache TTL.
func (c *client) savePeerCache() {
	// Skip if peer caching is disabled
	if c.config.PeerCacheFile == "" {
		return
	}

	c.peerCacheMu.Lock()
	defer c.peerCacheMu.Unlock()

	// Collect unique peers from all topics
	peerSet := make(map[peer.ID]struct{})

	c.mu.RLock()
	for _, topic := range c.topics {
		topicPeers := topic.ListPeers()
		for _, p := range topicPeers {
			peerSet[p] = struct{}{}
		}
	}
	c.mu.RUnlock()

	var current []cachedPeer
	now := time.Now()

	for p := range peerSet {
		if !c.peerTracker.isAuthor(p) {
			continue
		}
		if conns := c.host.Network().ConnsToPeer(p); len(conns) > 0 {
			var addrs []string
			for _, conn := range conns {
				addrs = append(addrs, conn.RemoteMultiaddr().String())
			}
			current = append(current, cachedPeer{
				ID:       p.String(),
				Name:     c.peerTracker.getName(p),
				Addrs:    addrs,
				LastSeen: now,
			})
		}
	}

	if len(current) == 0 {
		return
	}

	existing := loadPeerCache(c.config.PeerCacheFile, peerCacheTTL(c.config), c.logger)
	savePeerCache(mergePeerCache(existing, current, maxCachedPeers), c.config.PeerCacheFile, c.logger)
}

// mergePeerCache returns current plus every existing entry for a peer not in
// current, most recently seen first and at most limit long. Entries without a
// LastSeen sort last.
func mergePeerCache(existing, current []cachedPeer, limit int) []cachedPeer {
	byID := make(map[string]cachedPeer, len(existing)+len(current))
	for _, p := range existing {
		byID[p.ID] = p
	}
	for _, p := range current {
		byID[p.ID] = p
	}

	merged := make([]cachedPeer, 0, len(byID))
	for _, p := range byID {
		merged = append(merged, p)
	}
	slices.SortFunc(merged, func(a, b cachedPeer) int {
		if c := b.LastSeen.Compare(a.LastSeen); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})

	return merged[:min(len(merged), limit)]
}

// requestPeerAddresses asks connected peers if they know addresses for a target
// peer. At most one lookup per target, and maxConcurrentAddrLookups in total,
// run at a time; a call that would exceed either returns immediately.
func (c *client) requestPeerAddresses(targetPeerID peer.ID) {
	if started, _ := c.beginAddrLookup(targetPeerID); !started {
		return
	}
	c.lookupPeerAddresses(targetPeerID)
}

// lookupPeerAddresses runs a lookup reserved by beginAddrLookup and releases
// the reservation when done.
func (c *client) lookupPeerAddresses(targetPeerID peer.ID) {
	defer c.endAddrLookup(targetPeerID)

	peerName := c.peerTracker.getName(targetPeerID)

	// Get all directly connected peers
	connectedPeers := c.host.Network().Peers()

	c.logger.Debugf("Requesting addresses for peer %s from %d connected peers", peerName, len(connectedPeers))

	for _, connectedPeer := range connectedPeers {
		if c.ctx.Err() != nil {
			return
		}

		// Skip self
		if connectedPeer == c.host.ID() {
			continue
		}

		// Open stream to request peer addresses, preferring the half-close
		// framing and falling back to 1.0.0 for older peers.
		stream, err := c.host.NewStream(c.ctx, connectedPeer,
			protocol.ID(peerAddressRequestProtocolV2), protocol.ID(peerAddressRequestProtocol))
		if err != nil {
			// Only log if it's not a "protocol not supported" error
			if !strings.Contains(err.Error(), "protocols not supported") {
				c.logger.Debugf("Failed to open peer-addr-request stream to %s: %v", connectedPeer.String()[:16], err)
			}
			continue
		}

		addrs, err := c.exchangePeerAddressRequest(stream, targetPeerID)
		if err != nil {
			c.logger.Debugf("Peer address request to %s for %s failed: %v", connectedPeer.String()[:16], peerName, err)
			continue
		}

		c.logger.Debugf("Parsed response: %d addresses for %s", len(addrs), peerName)

		if len(addrs) > 0 {
			c.logger.Infof("Peer %s shared %d addresses for %s", connectedPeer.String()[:16], len(addrs), peerName)

			// Add addresses to peerstore
			maddrs := parseMultiaddrs(addrs[:min(len(addrs), maxSharedPeerAddresses)])
			c.host.Peerstore().AddAddrs(targetPeerID, maddrs, peerstore.PermanentAddrTTL)

			// Try to connect
			go c.tryConnectToTopicPeer(targetPeerID)
			return // Success, no need to ask other peers
		}
	}

	c.logger.Debugf("No connected peers had addresses for %s", peerName)
}

// beginAddrLookup marks targetPeerID as being looked up and reports whether
// the caller won that right. full reports that maxConcurrentAddrLookups are
// already running.
func (c *client) beginAddrLookup(targetPeerID peer.ID) (started, full bool) {
	c.addrLookupsMu.Lock()
	defer c.addrLookupsMu.Unlock()
	if _, inFlight := c.addrLookupsInFlight[targetPeerID]; inFlight {
		return false, false
	}
	if len(c.addrLookupsInFlight) >= maxConcurrentAddrLookups {
		return false, true
	}
	c.addrLookupsInFlight[targetPeerID] = struct{}{}
	return true, false
}

func (c *client) endAddrLookup(targetPeerID peer.ID) {
	c.addrLookupsMu.Lock()
	defer c.addrLookupsMu.Unlock()
	delete(c.addrLookupsInFlight, targetPeerID)
}

// exchangePeerAddressRequest sends targetPeerID over an open peer-address
// stream and returns the responder's address list. The whole exchange runs
// under one deadline so a responder that never answers cannot pin the caller,
// and the response is size-bounded. The stream is closed on success and reset
// on any failure so the responder learns the exchange was abandoned.
func (c *client) exchangePeerAddressRequest(stream network.Stream, targetPeerID peer.ID) ([]string, error) {
	addrs, err := c.doPeerAddressExchange(stream, targetPeerID)
	if err != nil {
		_ = stream.Reset()
		return nil, err
	}
	_ = stream.Close()
	return addrs, nil
}

func (c *client) doPeerAddressExchange(stream network.Stream, targetPeerID peer.ID) ([]string, error) {
	if err := stream.SetDeadline(time.Now().Add(c.peerAddrStreamTimeout)); err != nil {
		return nil, fmt.Errorf("set deadline: %w", err)
	}

	if _, err := stream.Write([]byte(targetPeerID.String())); err != nil {
		return nil, fmt.Errorf("write request: %w", err)
	}

	// Half-close so a 1.1.0 responder sees EOF. A 1.0.0 responder has already
	// received the data in its single read, so this is harmless there.
	if err := stream.CloseWrite(); err != nil {
		return nil, fmt.Errorf("close write: %w", err)
	}

	// The responder closes its side once the JSON is written, so read to EOF.
	raw, err := io.ReadAll(io.LimitReader(stream, maxPeerAddressResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if len(raw) > maxPeerAddressResponseBytes {
		return nil, errPeerAddressResponseTooLarge
	}

	var addrs []string
	if err := json.Unmarshal(raw, &addrs); err != nil {
		return nil, fmt.Errorf("parse response: %w", err)
	}

	return addrs, nil
}

// handlePeerAddressRequest handles incoming requests for peer addresses.
//
// Everything the requester sends is untrusted: the read is bounded in both
// size and time, requests are rate limited per peer, and request bytes are
// never echoed into the log. Per-request logging is at debug level; the first
// rejection of a peer per rate-limit window is logged once at warn level.
func (c *client) handlePeerAddressRequest(stream network.Stream) {
	remote := stream.Conn().RemotePeer()

	if allowed, firstRejection := c.peerAddrLimiter.allow(remote, time.Now()); !allowed {
		if firstRejection {
			c.logger.Warnf("Peer %s exceeded %d peer address requests per %s; resetting further requests this window", remote.String()[:16], peerAddressRequestsPerWindow, peerAddressRequestWindow)
		}
		_ = stream.Reset()
		return
	}

	// Reset on failure so the requester sees an error rather than a clean EOF.
	if err := c.servePeerAddressRequest(stream, remote); err != nil {
		c.logger.Debugf("Rejected peer address request from %s: %v", remote.String()[:16], err)
		_ = stream.Reset()
		return
	}
	_ = stream.Close()
}

// servePeerAddressRequest reads one request from stream and writes the reply.
func (c *client) servePeerAddressRequest(stream network.Stream, remote peer.ID) error {
	if err := stream.SetDeadline(time.Now().Add(c.peerAddrStreamTimeout)); err != nil {
		return fmt.Errorf("set deadline: %w", err)
	}

	c.logger.Debugf("Received peer address request from %s", remote.String()[:16])

	requestedPeerID, err := readPeerIDRequest(stream, stream.Protocol())
	if err != nil {
		return err
	}

	// Only share direct addresses, never relay circuits.
	addrStrs := c.directPeerAddresses(requestedPeerID)

	c.logger.Debugf("Peer address request from %s for %s: sharing %d direct addresses",
		c.peerTracker.getName(remote), c.peerTracker.getName(requestedPeerID), len(addrStrs))

	response, err := json.Marshal(addrStrs)
	if err != nil {
		return fmt.Errorf("encode response: %w", err)
	}
	if _, err := stream.Write(response); err != nil {
		return fmt.Errorf("write response: %w", err)
	}
	return nil
}

// readPeerIDRequest reads and decodes the encoded peer ID of a request.
//
// A 1.1.0 requester half-closes after writing, so the ID is read to EOF and
// fragmentation is handled. A 1.0.0 requester does not half-close and the
// request carries no length prefix, so the legacy framing is one read: the ID
// is written in a single call and yamux delivers that frame atomically, so in
// practice the read returns the whole ID. Should a legacy request ever arrive
// fragmented, the bytes are never accumulated speculatively, because a prefix
// of a base58 peer ID can itself decode as a different, valid
// identity-multihash peer ID; every such prefix is shorter than any real peer
// ID and is rejected by the minPeerIDBytes check, so the request fails rather
// than being answered for the wrong peer.
func readPeerIDRequest(r io.Reader, proto protocol.ID) (peer.ID, error) {
	var (
		raw []byte
		err error
	)
	if proto == peerAddressRequestProtocolV2 {
		raw, err = io.ReadAll(io.LimitReader(r, maxPeerIDRequestBytes+1))
	} else {
		raw, err = readLegacyPeerIDRequest(r)
	}
	if err != nil {
		return "", err
	}
	if len(raw) > maxPeerIDRequestBytes {
		return "", errPeerIDRequestTooLarge
	}

	id, err := peer.Decode(string(raw))
	if err != nil || len(id) < minPeerIDBytes {
		// Never echo request bytes: they are attacker-controlled.
		return "", fmt.Errorf("%w (%d bytes)", errPeerIDRequestInvalid, len(raw))
	}
	return id, nil
}

// readLegacyPeerIDRequest performs the single bounded read of the 1.0.0 framing.
func readLegacyPeerIDRequest(r io.Reader) ([]byte, error) {
	buf := make([]byte, maxPeerIDRequestBytes+1)
	n, err := r.Read(buf)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return buf[:n], nil
}

// directPeerAddresses returns up to maxSharedPeerAddresses peerstore addresses
// for id, excluding relay circuit addresses. The result is never nil so it
// marshals as "[]".
func (c *client) directPeerAddresses(id peer.ID) []string {
	addrs := c.host.Peerstore().Addrs(id)
	direct := make([]string, 0, min(len(addrs), maxSharedPeerAddresses))
	for _, addr := range addrs {
		if len(direct) == maxSharedPeerAddresses {
			break
		}
		s := addr.String()
		if strings.Contains(s, "/p2p-circuit") {
			continue
		}
		direct = append(direct, s)
	}
	return direct
}

// Helper functions

type discoveryNotifee struct {
	h      host.Host
	ctx    context.Context //nolint:containedctx // Required for peer connection in callback
	logger logger
}

func (n *discoveryNotifee) HandlePeerFound(pi peer.AddrInfo) {
	if n.h.ID() == pi.ID {
		return
	}

	if err := n.h.Connect(n.ctx, pi); err == nil {
		n.logger.Infof("Connected to peer: %s", pi.ID.String())
	}
}

func loadPeerCache(cacheFile string, ttl time.Duration, logger logger) []cachedPeer {
	// #nosec G304 -- cacheFile is from config, not user input
	file, err := os.Open(cacheFile)
	if err != nil {
		if !os.IsNotExist(err) {
			logger.Warnf("Failed to open peer cache: %v", err)
		}
		return nil
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			logger.Warnf("Failed to close peer cache file: %v", closeErr)
		}
	}()

	data, err := io.ReadAll(file)
	if err != nil {
		logger.Warnf("Failed to read peer cache: %v", err)
		return nil
	}

	var peers []cachedPeer
	if err := json.Unmarshal(data, &peers); err != nil {
		logger.Warnf("Failed to parse peer cache: %v", err)
		return nil
	}

	// Skip eviction if TTL is negative
	if ttl < 0 {
		return peers
	}

	return evictStalePeers(peers, ttl, logger)
}

func evictStalePeers(peers []cachedPeer, ttl time.Duration, logger logger) []cachedPeer {
	now := time.Now()
	threshold := now.Add(-ttl)
	validPeers := make([]cachedPeer, 0, len(peers))
	evicted := 0

	for _, p := range peers {
		if p.LastSeen.IsZero() {
			// Safely truncate peer ID for logging
			peerID := p.ID
			if len(peerID) > 16 {
				peerID = peerID[:16]
			}
			logger.Debugf("Peer %s has no LastSeen timestamp, keeping for now", peerID)
			validPeers = append(validPeers, p)
		} else if p.LastSeen.After(threshold) {
			validPeers = append(validPeers, p)
		} else {
			evicted++
		}
	}

	if evicted > 0 {
		logger.Infof("Evicted %d stale peers (not seen for > %v)", evicted, ttl)
	}

	return validPeers
}

func savePeerCache(peers []cachedPeer, cacheFile string, logger logger) {
	data, err := json.MarshalIndent(peers, "", "  ")
	if err != nil {
		logger.Warnf("Failed to marshal peer cache: %v", err)
		return
	}

	if err := writeFileAtomic(cacheFile, data); err != nil {
		logger.Warnf("Failed to write peer cache: %v", err)
	}
}

// leftoverTempFileAge is how old a temporary cache file must be before it is
// treated as left behind by a crash. Younger ones may belong to a writer that
// is still running, in this process or another sharing the file.
const leftoverTempFileAge = time.Minute

// tempFilePrefix is the name prefix of writeFileAtomic's temporary files for
// path.
func tempFilePrefix(path string) string {
	return filepath.Base(path) + ".tmp-"
}

// removeLeftoverTempFiles deletes temporary files writeFileAtomic left beside
// path when the process died between writing one and renaming it.
func removeLeftoverTempFiles(path string, log logger) {
	dir, prefix := filepath.Dir(path), tempFilePrefix(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.Type().IsRegular() || !strings.HasPrefix(e.Name(), prefix) {
			continue
		}
		info, err := e.Info()
		if err != nil || time.Since(info.ModTime()) < leftoverTempFileAge {
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
			log.Warnf("Failed to remove leftover peer cache temp file: %v", err)
		}
	}
}

// writeFileAtomic writes data to a temporary file beside path and renames it
// over path, so a concurrent reader or a crash never sees a partial file. The
// file is created with mode 0600.
func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), tempFilePrefix(path)+"*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()

	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmpName, path)
	}
	if err != nil {
		_ = os.Remove(tmpName)
	}
	return err
}

func parseMultiaddrs(addrs []string) []multiaddr.Multiaddr {
	maddrs := make([]multiaddr.Multiaddr, 0, len(addrs))
	for _, addrStr := range addrs {
		maddr, err := multiaddr.NewMultiaddr(addrStr)
		if err != nil {
			continue
		}
		maddrs = append(maddrs, maddr)
	}
	return maddrs
}

func connectToCachedPeers(ctx context.Context, h host.Host, cachedPeers []cachedPeer, logger logger) {
	for _, cp := range cachedPeers {
		peerID, err := peer.Decode(cp.ID)
		if err != nil {
			logger.Warnf("Invalid cached peer ID %s: %v", cp.ID, err)
			continue
		}

		if h.Network().Connectedness(peerID) == network.Connected {
			continue
		}

		maddrs := parseMultiaddrs(cp.Addrs)
		if len(maddrs) == 0 {
			continue
		}

		addrInfo := peer.AddrInfo{
			ID:    peerID,
			Addrs: maddrs,
		}

		go func(ai peer.AddrInfo, name string) {
			if err := h.Connect(ctx, ai); err == nil {
				logger.Infof("Reconnected to cached peer: %s [%s]", name, ai.ID.String())
			} else {
				logger.Warnf("Failed to reconnect to cached peer %s [%s]: %v", name, ai.ID.String(), err)
			}
		}(addrInfo, cp.Name)
	}
}

// GeneratePrivateKey generates a new Ed25519 private key.
// Use this function to create a new key for Config.PrivateKey when setting up a new peer.
func GeneratePrivateKey() (crypto.PrivKey, error) {
	priv, _, err := crypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("failed to generate key: %w", err)
	}

	return priv, nil
}

// PrivateKeyToHex converts a private key to a hex string for storage.
func PrivateKeyToHex(priv crypto.PrivKey) (string, error) {
	keyBytes, err := crypto.MarshalPrivateKey(priv)
	if err != nil {
		return "", fmt.Errorf("failed to marshal key: %w", err)
	}
	return hex.EncodeToString(keyBytes), nil
}

// PrivateKeyFromHex loads a private key from a hex string.
func PrivateKeyFromHex(keyHex string) (crypto.PrivKey, error) {
	keyBytes, err := hex.DecodeString(keyHex)
	if err != nil {
		return nil, fmt.Errorf("failed to decode hex key: %w", err)
	}

	priv, err := crypto.UnmarshalPrivateKey(keyBytes)
	if err != nil {
		return nil, fmt.Errorf("failed to unmarshal private key: %w", err)
	}

	return priv, nil
}
