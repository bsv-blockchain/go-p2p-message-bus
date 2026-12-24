<div align="center">

# 🛰&nbsp;&nbsp;go-p2p-message-bus

**Idiomatic Go P2P messaging library with auto-discovery, NAT traversal, and channel-based pub/sub.**

<br/>

<a href="https://github.com/bsv-blockchain/go-p2p-message-bus/releases"><img src="https://img.shields.io/github/release-pre/bsv-blockchain/go-p2p-message-bus?include_prereleases&style=flat-square&logo=github&color=black" alt="Release"></a>
<a href="https://golang.org/"><img src="https://img.shields.io/github/go-mod/go-version/bsv-blockchain/go-p2p-message-bus?style=flat-square&logo=go&color=00ADD8" alt="Go Version"></a>
<a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue?style=flat-square&logo=springsecurity&logoColor=white" alt="License"></a>

<br/>

<table align="center" border="0">
  <tr>
    <td align="right">
       <code>CI / CD</code> &nbsp;&nbsp;
    </td>
    <td align="left">
       <a href="https://github.com/bsv-blockchain/go-p2p-message-bus/actions"><img src="https://img.shields.io/github/actions/workflow/status/bsv-blockchain/go-p2p-message-bus/fortress.yml?branch=main&label=build&logo=github&style=flat-square" alt="Build"></a>
       <a href="https://github.com/bsv-blockchain/go-p2p-message-bus/actions"><img src="https://img.shields.io/github/last-commit/bsv-blockchain/go-p2p-message-bus?style=flat-square&logo=git&logoColor=white&label=last%20update" alt="Last Commit"></a>
    </td>
    <td align="right">
       &nbsp;&nbsp;&nbsp;&nbsp; <code>Quality</code> &nbsp;&nbsp;
    </td>
    <td align="left">
       <a href="https://codecov.io/gh/bsv-blockchain/go-p2p-message-bus"><img src="https://codecov.io/gh/bsv-blockchain/go-p2p-message-bus/branch/main/graph/badge.svg?style=flat-square" alt="Coverage"></a>
    </td>
  </tr>

  <tr>
    <td align="right">
       <code>Security</code> &nbsp;&nbsp;
    </td>
    <td align="left">
       <a href="https://scorecard.dev/viewer/?uri=github.com/bsv-blockchain/go-p2p-message-bus"><img src="https://api.scorecard.dev/projects/github.com/bsv-blockchain/go-p2p-message-bus/badge?style=flat-square" alt="Scorecard"></a>
       <a href=".github/SECURITY.md"><img src="https://img.shields.io/badge/policy-active-success?style=flat-square&logo=security&logoColor=white" alt="Security"></a>
    </td>
    <td align="right">
       &nbsp;&nbsp;&nbsp;&nbsp; <code>Community</code> &nbsp;&nbsp;
    </td>
    <td align="left">
       <a href="https://github.com/bsv-blockchain/go-p2p-message-bus/graphs/contributors"><img src="https://img.shields.io/github/contributors/bsv-blockchain/go-p2p-message-bus?style=flat-square&color=orange" alt="Contributors"></a>
       <a href="https://deepwiki.com/bsv-blockchain/go-p2p-message-bus"><img src="https://deepwiki.com/badge.svg" alt="Ask DeepWiki"></a>
    </td>
  </tr>
</table>

</div>

<br/>
<br/>

<div align="center">

### <code>Project Navigation</code>

</div>

<table align="center">
  <tr>
    <td align="center" width="33%">
       📦&nbsp;<a href="#-installation"><code>Installation</code></a>
    </td>
    <td align="center" width="33%">
       🧪&nbsp;<a href="#-examples--tests"><code>Examples&nbsp;&&nbsp;Tests</code></a>
    </td>
    <td align="center" width="33%">
       📚&nbsp;<a href="#-documentation"><code>Documentation</code></a>
    </td>
  </tr>
  <tr>
    <td align="center">
       🤝&nbsp;<a href="#-contributing"><code>Contributing</code></a>
    </td>
    <td align="center">
       🛠️&nbsp;<a href="#-code-standards"><code>Code&nbsp;Standards</code></a>
    </td>
    <td align="center">
       ⚡&nbsp;<a href="#-benchmarks"><code>Benchmarks</code></a>
    </td>
  </tr>
  <tr>
    <td align="center">
       🤖&nbsp;<a href="#-ai-usage--assistant-guidelines"><code>AI&nbsp;Usage</code></a>
    </td>
    <td align="center">
       📝&nbsp;<a href="#-license"><code>License</code></a>
    </td>
    <td align="center">
       👥&nbsp;<a href="#-maintainers"><code>Maintainers</code></a>
    </td>
  </tr>
</table>
<br/>

## 🧩 What's Inside?

## Features

- **Simple API**: Create a client, subscribe to topics, and publish messages with minimal code
- **Channel-based**: Receive messages through Go channels for idiomatic concurrent programming
- **Auto-discovery**: Automatic peer discovery via DHT, mDNS, and peer caching
- **NAT traversal**: Built-in support for hole punching and relay connections
- **Persistent peers**: Automatically caches and reconnects to known peers
- **Connection limiting**: Smart connection manager prioritizes topic peers over routing peers (default: 25-35 connections)

<br/>

## 🚀 Quick Start

<details>
<summary><strong>Get started in 60 seconds</strong></summary>
<br/>

```go
package main

import (
    "fmt"
    "log"

    "github.com/bsv-blockchain/go-p2p-message-bus"
)

func main() {
    // Generate a private key (do this once and save it)
    keyHex, err := p2p.GeneratePrivateKeyHex()
    if err != nil {
        log.Fatal(err)
    }
    // In production, save keyHex to config file, env var, or database

    // Create a P2P client
    client, err := p2p.NewPeer(p2p.Config{
        Name:          "my-node",
        PrivateKeyHex: keyHex,
    })
    if err != nil {
        log.Fatal(err)
    }
    defer client.Close()

    // Subscribe to a topic
    msgChan := client.Subscribe("my-topic")

    // Receive messages
    go func() {
        for msg := range msgChan {
            fmt.Printf("Received from %s: %s\n", msg.From, string(msg.Data))
        }
    }()

    // Publish a message
    if err := client.Publish("my-topic", []byte("Hello, P2P!")); err != nil {
        log.Printf("Error publishing: %v", err)
    }

    // Get connected peers
    peers := client.GetPeers()
    for _, peer := range peers {
        fmt.Printf("Peer: %s [%s]\n", peer.Name, peer.ID)
    }

    select {} // Wait forever
}
```

</details>

<br/>

## 📦 Installation

**go-p2p-message-bus** requires a [supported release of Go](https://golang.org/doc/devel/release.html#policy).
```shell script
go get -u github.com/bsv-blockchain/go-p2p-message-bus
```

**Patched go-libp2p-pubsub.** This module replaces `github.com/libp2p/go-libp2p-pubsub` with a fork that fixes peers dropping out of every topic, while still connected, after a node with a fixed identity is restarted while its old process is still up (a default Kubernetes rolling update). Go applies `replace` directives only in the main module, so applications using this library must add the same line to their own `go.mod` (copy it from this repository's `go.mod`):

```
replace github.com/libp2p/go-libp2p-pubsub => github.com/bsv-blockchain/go-libp2p-pubsub v0.0.0-20261116215801-19a1e16454d6
```

Check with `go list -m github.com/libp2p/go-libp2p-pubsub`, which should show the replacement. Without it, `NewClient` logs a warning at startup. The replace will be removed once the fix is released upstream.

<br/>

## 📚 Documentation

- **API Reference** – Dive into the godocs at [pkg.go.dev/github.com/bsv-blockchain/go-p2p-message-bus](https://pkg.go.dev/github.com/bsv-blockchain/go-p2p-message-bus)
- **Usage Examples** – Browse practical patterns either the [examples directory](cmd/example) or the example tests
- **Benchmarks** – Check the latest numbers in the benchmark results
- **Test Suite** – Review both the unit tests and fuzz tests (powered by [`testify`](https://github.com/stretchr/testify))

<details>
<summary><strong><code>API Reference</code></strong></summary>
<br/>

<details>
<summary><strong>Config</strong></summary>
<br/>

```go
type Config struct {
    Name           string         // Required: identifier for this peer (receivers keep at most 64 printable bytes)
    BootstrapPeers []string       // Optional: initial peers to connect to
    Logger         Logger         // Optional: custom logger (uses DefaultLogger if not provided)
    PrivateKey     crypto.PrivKey // Required: private key for persistent peer ID
    PeerCacheFile  string         // Optional: file path for peer persistence
    AnnounceAddrs  []string       // Optional: addresses to advertise to peers (for K8s)
}
```

**Logger Interface:**

The library defines a `Logger` interface and provides a `DefaultLogger` implementation:

```go
type Logger interface {
    Debugf(format string, v ...any)
    Infof(format string, v ...any)
    Warnf(format string, v ...any)
    Errorf(format string, v ...any)
}

// DefaultLogger is provided out of the box
logger := &p2p.DefaultLogger{}

// Or use your own custom logger that implements the interface
```

**Persistent Peer Identity:**

The `PrivateKeyHex` field is **required** to ensure consistent peer IDs across restarts:

```go
// Generate a new key for first-time setup
keyHex, err := p2p.GeneratePrivateKeyHex()
if err != nil {
    log.Fatal(err)
}
// Save keyHex somewhere (env var, config file, database, etc.)

// Create client with the saved key
client, err := p2p.NewPeer(p2p.Config{
    Name:          "node1",
    PrivateKeyHex: keyHex,
})

// You can also retrieve the key from an existing client
retrievedKey, _ := client.GetPrivateKeyHex()
```

**Peer Persistence:**

The `PeerCacheFile` field is optional and enables peer persistence for faster reconnection:

```go
client, err := p2p.NewPeer(p2p.Config{
    Name:          "node1",
    PrivateKey:    privKey,
    PeerCacheFile: "peers.json", // Enable peer caching
})
```

When enabled:
- Connected topic peers are saved to the specified file, at most once every 30 seconds
- Each save merges into the existing file: peers not connected right now are kept until they are older than `PeerCacheTTL` (default 24h), and the newest 100 peers are kept
- Only peers that have sent a valid message are cached; announcing a topic subscription is not enough
- The file is replaced atomically (written to a temporary file in the same directory, then renamed), so its directory must be writable; it is also saved once more on `Close`
- On restart, the client will reconnect to previously known peers
- This significantly speeds up network reconnection
- If not provided, peer caching is disabled

**Resource Manager Limits:**

The libp2p resource manager caps connections, streams and file descriptors. By default go-libp2p auto-scales these limits to the host's memory and file-descriptor limits, so the inbound connection limit can land in the low hundreds on a small host. Nodes that take heavy inbound churn, such as bootstrap or DHT server nodes, should set the limits explicitly with `ResourceLimits`:

```go
client, err := p2p.NewClient(p2p.Config{
    Name:       "bootstrap1",
    PrivateKey: privKey,
    ResourceLimits: p2p.ResourceLimits{
        Conns:        8192, // system-wide, inbound + outbound; must be >= MaxConnections
        ConnsInbound: 4096,
        FD:           8192,
        // Optional per-subnet caps; a non-empty list replaces go-libp2p's default for that family.
        IPv4SubnetLimits: []p2p.SubnetConnLimit{{PrefixLength: 32, Conns: 8}, {PrefixLength: 24, Conns: 32}},
    },
})
```

| Field | Scope | go-libp2p default when unset |
|---|---|---|
| `Conns`, `ConnsInbound`, `ConnsOutbound` | system | auto-scaled |
| `Streams`, `StreamsInbound`, `StreamsOutbound` | system | auto-scaled |
| `FD` | system | auto-scaled |
| `PeerConns`, `PeerConnsInbound`, `PeerStreamsInbound` | each peer | auto-scaled |
| `IPv4SubnetLimits` | each IPv4 subnet | 8 connections per address (/32) |
| `IPv6SubnetLimits` | each IPv6 subnet | 8 per /56, 64 per /48 |

- Zero (or an empty list) keeps the go-libp2p default for that field; a zero `ResourceLimits` leaves the resource manager entirely to go-libp2p, as before
- Overrides apply on top of the auto-scaled defaults, so setting one field never changes another (raising `Conns` does not raise `ConnsOutbound`)
- An inbound or outbound limit you set can't exceed its total, whether the total is set or auto-scaled: raising `ConnsInbound` above the auto-scaled `Conns` needs `Conns` set too, otherwise libp2p would silently cap it. Lowering only a total is fine; libp2p caps the unset directional limits at it
- `FD` also caps inbound connections (each TCP connection holds a file descriptor), so raise it together with `ConnsInbound`
- `NewClient` rejects negative values, a set inbound/outbound part larger than its effective total (`ConnsInbound > Conns`, `StreamsInbound > Streams`, `PeerConnsInbound > PeerConns`, ...), `Conns` below `MaxConnections`, and subnet entries with an out-of-range prefix or a non-positive count
- The effective system limits are logged once at startup: `Resource manager system limits: conns=... inbound=... outbound=... streams=... fd=... memory=...`
- The `libp2p_rcmgr_*` Prometheus metrics keep working and report the effective limits

**The DHT:**

In `DHTMode` "server" (the default) and "client" the client joins a DHT of this library's own, `/p2p-msg-bus/kad/1.0.0`, and uses it to find the other peers on each topic. It does not join the public IPFS DHT.

```go
client, err := p2p.NewClient(p2p.Config{
    Name:       "node1",
    PrivateKey: privKey,
    BootstrapPeers: []string{"/dns4/server1.example.com/tcp/9905/p2p/12D3KooW..."},
    DHTMaxProviderRecords:        100_000, // the default
    DHTMaxProviderRecordsPerPeer: 64,      // the default
})
```

- **Prefix:** `DHTProtocolPrefix` names the DHT; the protocol is `<prefix>/kad/1.0.0`. Empty means `DefaultDHTProtocolPrefix` (`/p2p-msg-bus`), which serves every BSV network because topic names carry the network. `/ipfs` explicitly joins the public IPFS DHT, where any IPFS node can store records on a server-mode node. A prefix must start with `/`, must not end with one, and must have no empty segment or whitespace
- **Bootstrap peers:** with `BootstrapPeers` empty the client still dials the public IPFS bootstrap peers and uses them as relays, but they do not speak this DHT, so DHT discovery finds nobody through them. `NewClient` logs a warning. List servers on your own DHT in `BootstrapPeers`
- **Limits:** a server holds provider records ("peer P has topic key K") for other peers, for up to 48h. `DHTMaxProviderRecords` caps how many it holds, and `DHTMaxProviderRecordsPerPeer` how many name one provider. Over a limit the record written longest ago is evicted (the provider's own oldest for the per-peer limit); a refresh of a record already held is not a new record. Up to 256 more records may wait in kad-dht's write buffer, outside both limits. A node's own records, one per topic it advertises, count towards its per-peer limit. Zero means the default and negative values are rejected
- **Many topics on one node:** a node announces each topic it joins, and all of them again every 3 hours. If it joins more topics than `DHTMaxProviderRecordsPerPeer`, the DHT servers evict its oldest records without telling it, and it cannot be found through the DHT for those topics. Raise the limit on the DHT servers; raising it on that node alone is not enough
- **Value records:** `PUT_VALUE` and `GET_VALUE` are turned off, as this library does not use them. They stay on with `/ipfs`, where kad-dht requires them

**Compatibility:** earlier releases joined the public IPFS DHT (`/ipfs/kad/1.0.0`). A node on this release and a node on an earlier one, or any two nodes with different prefixes, cannot find each other through the DHT. Messages still pass between them through a peer that both are connected to and that subscribes to the topic. A node in `DHTMode` "off" can also get a direct connection to the other through the peer-address exchange with that peer; nodes with the DHT on do not use that exchange.

**Restricting Which Peers You Accept Messages From:**

The `AllowedPublisherIDs` field restricts inbound pubsub messages to a known set of publishers. It gates message authorship only — not connections, not streams, not the peer-address exchange. It is empty by default, which accepts messages from everyone:

```go
client, err := p2p.NewClient(p2p.Config{
    Name:       "node1",
    PrivateKey: privKey,
    AllowedPublisherIDs: []string{
        "12D3KooWA...",
        "12D3KooWB...",
    },
})
```

When set:

- Messages authored by any other peer are neither delivered to subscribers nor forwarded to the mesh
- The sending peer's GossipSub score is not penalized — a peer you do not listen to has not misbehaved
- Connections are unaffected: unlisted peers are still dialed, still kept connected, and still served the peer-address exchange protocol
- On a network where peers run GossipSub scoring, persistently failing to forward non-allowlisted peers' messages can degrade this node's own mesh delivery score and get it pruned or graylisted, in turn degrading delivery for the allowlisted peers too
- Your own peer ID is added automatically, as are the peer IDs that `StaticPeers` entries name directly with a `/p2p/` component. For a relayed (`/p2p-circuit/`) address the ID taken is the target's, not the relay's. `BootstrapPeers` are not added
- Publisher IDs come only from configuration text — `AllowedPublisherIDs` and the `/p2p/` components of `StaticPeers` — never from DNS. A bare `/dnsaddr/<host>` entry has no suffix for the resolver to filter its TXT records against, so trusting what it resolves to would let whoever answers that lookup pick this node's publishers. Such an entry contributes no ID, is warned about at startup, and the set is never rebuilt — use the `/dnsaddr/<host>/p2p/<id>` form when this allowlist is in use
- Listing an address under `StaticPeers` therefore grants it publisher trust; listing the same address under `BootstrapPeers` does not
- Filtered peers never reach the message-receive path, so they are never recorded as topic peers: while filtered they do not appear in `GetPeers()` output at all, even though they stay connected, and no peer-address discovery is attempted for them. `PeerCacheFile` does not follow `GetPeers()` here — it is written from the GossipSub topic peer lists, so a filtered peer is still cached and still re-dialed at the next startup. The allowlist gates messages, not connections
- An entry that is not a valid peer ID makes `NewClient` fail

Filtering is on the authenticated libp2p peer ID of the message author, so it cannot be bypassed by a peer claiming another peer's `Name`. Note that this is an identity filter, not a content filter, and it does not protect against a compromised key belonging to a listed peer. It filters on authorship, not on freshness or liveness: a message an allowlisted publisher authored once can be replayed by any peer and will be delivered as new once libp2p's seen-cache window for it has passed, so reject stale or duplicate work at the application layer if that matters.

**Validating Messages Before They Are Relayed:**

GossipSub forwards a message to the mesh before `Subscribe` hands it to you, so a size check in your subscriber protects only your own node. `TopicValidators` runs before delivery and before forwarding:

```go
client, err := p2p.NewClient(p2p.Config{
    Name:       "node1",
    PrivateKey: privKey,
    TopicValidators: map[string]p2p.TopicValidator{
        "myapp-block": {
            MaxPayloadSize: 10 * 1024,
            // Optional, runs on the decoded payload; must be cheap, non-blocking,
            // and must not modify data (subscribers receive the same slice).
            Validate: func(ctx context.Context, from peer.ID, data []byte) pubsub.ValidationResult {
                if !json.Valid(data) {
                    return pubsub.ValidationReject
                }
                return pubsub.ValidationAccept
            },
        },
    },
})
```

- The key is the topic name exactly as passed to `Subscribe` and `Publish`
- `MaxPayloadSize` is required. The raw envelope is size-checked before it is decoded, so an oversized message costs no decoding work
- A failing message is rejected: it is neither delivered nor forwarded. With peer scoring on, pubsub charges the rejection to the peer that forwarded it, on topics whose score params weight invalid deliveries. `Validate` may return `ValidationIgnore` instead to drop without penalty
- Messages the `AllowedPublisherIDs` filter drops are ignored, never rejected, so the allowlist's no-penalty promise holds
- `Publish` sends `Name` sanitized to 64 printable bytes, the form receivers keep anyway, so a long name cannot push a payload over the limit
- `Validate` receives the authenticated author's peer ID, not the peer that forwarded the message
- Your own publishes pass the same validator; a rejected `Publish` returns a `pubsub.ValidationError`
- Rejections are logged as one aggregate line per topic per interval: `Dropped N message(s) on topic <topic> that failed validation since the last report`

`MaxMessageSize` overrides the pubsub wire limit (default 1MiB), but it limits whole RPC frames, not single messages. A peer packs several messages and control traffic into one frame sized by its own limit, and a frame over the receiver's limit resets the stream. That cuts both ways: lowered, you reset streams from peers on the default; raised, peers on the default reset the streams you send larger frames on. Change it only when every peer on the network runs the same limit; use `TopicValidators` to bound message sizes.

**Custom Connection Gating and Dropping Peers:**

For plain peer, IP and subnet bans, use the client's own `BlockPeer`, `BlockAddr` and `BlockSubnet` (see **BlockAddr / BlockSubnet / BlockPeer** below). They refuse new connections and close the open ones, and they also close a connection whose handshake was already under way when the block was added.

`ConnectionGater` takes any libp2p `connmgr.ConnectionGater`, which libp2p consults on every outbound dial and inbound accept. Use it for admission rules that a ban list can't express. `DisconnectPeer` closes the connections to a peer without banning it, or drops a peer you have just refused in your own gater. It is not part of `Client`, so reach it through the `PeerDisconnector` interface:

```go
client, err := p2p.NewClient(p2p.Config{
    Name:            "node1",
    PrivateKey:      privKey,
    ConnectionGater: myGater, // your connmgr.ConnectionGater
})

// Ban a peer: refuse it from now on and drop its current connections.
_ = client.BlockPeer(badPeer.String())

// Drop a peer without banning it; it may reconnect at once.
_ = client.(p2p.PeerDisconnector).DisconnectPeer(ctx, otherPeer)
```

- The client's own gater always runs in front of yours, whatever `AllowPrivateIPs` is: it holds the `BlockAddr` / `BlockSubnet` / `BlockPeer` rules and, unless `AllowPrivateIPs` is set, the built-in private-range blocks. A connection is admitted only if both admit it
- The gater's methods sit on the dial and accept path, so they must be fast and must not block
- Outbound dials are refused before any connection is made. Inbound, an address or subnet ban refuses the connection before any handshake, but a peer-ID ban can only act once the security handshake has authenticated the peer, so each redial from a banned peer ID still costs one handshake
- `DisconnectPeer` returns `ErrClientClosed` after `Close`
- `DisconnectPeer` alone does not keep a peer away: the DHT and pubsub can redial any peer within milliseconds, so without a block it may have no lasting effect. To keep the peer away, use `BlockPeer`, which also closes its connections, or refuse it in your gater as well
- A ban in your own gater can miss one connection; the client's `Block*` rules don't have this gap. `conngater.BasicConnectionGater` admits every outbound connection in `InterceptSecured`, assuming `InterceptPeerDial` already checked it. A dial to the banned peer that passed `InterceptPeerDial` before `gater.BlockPeer` and completes after `DisconnectPeer` therefore survives the ban. For a hard guarantee, also refuse the peer in `InterceptUpgraded`, which the swarm calls for both directions
- Disconnecting a peer that is not connected is not an error

**Kubernetes Support:**

The `AnnounceAddrs` field allows you to specify the external addresses that your peer should advertise. This is essential in Kubernetes where the pod's internal IP differs from the externally accessible address:

```go
// Get external address from environment or K8s service
externalIP := os.Getenv("EXTERNAL_IP")      // e.g., "203.0.113.1"
externalPort := os.Getenv("EXTERNAL_PORT")  // e.g., "30001"

client, err := p2p.NewPeer(p2p.Config{
    Name:       "node1",
    PrivateKey: privKey,
    AnnounceAddrs: []string{
        fmt.Sprintf("/ip4/%s/tcp/%s", externalIP, externalPort),
    },
})
```

Common Kubernetes scenarios:
- **LoadBalancer Service**: Use the external IP of the LoadBalancer
- **NodePort Service**: Use the node's external IP and the NodePort
- **Ingress with TCP**: Use the ingress external IP and configured port

Without `AnnounceAddrs`, libp2p will announce the pod's internal IP, which won't be reachable from outside the cluster.

</details>

<details>
<summary><strong>Client Methods</strong></summary>
<br/>

**GeneratePrivateKeyHex**

```go
func GeneratePrivateKeyHex() (string, error)
```

Generates a new Ed25519 private key and returns it as a hex string. Use this function to create a new key for `Config.PrivateKeyHex` when setting up a new peer for the first time.

**NewPeer**

```go
func NewPeer(config Config) (*Client, error)
```

Creates and starts a new P2P client. The client automatically:
- Creates a libp2p host with NAT traversal support
- Bootstraps to the DHT network
- Starts peer discovery (DHT + mDNS)
- Connects to cached peers from previous sessions

**Note:** Requires `Config.PrivateKeyHex` to be set. Use `GeneratePrivateKeyHex()` to create a new key.

**Subscribe**

```go
func (c *Client) Subscribe(topic string) <-chan Message
```

Subscribes to a topic and returns a channel that receives messages. The channel is closed when the client is closed (a `Subscribe` issued after `Close` returns an already-closed channel).

**Publish**

```go
func (c *Client) Publish(topic string, data []byte) error
```

Publishes a message to a topic. The message is broadcast to all peers subscribed to the topic.

**GetPeers**

```go
func (c *Client) GetPeers() []PeerInfo
```

Returns the peers that authored a message on a joined topic and are connected now or were heard from within the last hour. At most 10,000 such authors are tracked; connected ones are always kept.

**PeerAddrs**

```go
func (c *Client) PeerAddrs(peerID string) []string
```

Returns the remote multiaddrs of the open connections to one peer, the same strings `GetPeers` reports as `Addrs`, or `nil` if there are none or `peerID` does not decode. It reads only the connection table, so its cost is proportional to that peer's connections rather than to the tracked authors, and it also covers connected peers that have never authored a message. Use it instead of scanning `GetPeers` when checking one peer at a time; `len(c.PeerAddrs(id)) > 0` tells whether the peer is connected.

**TopicPeers**

```go
func (c *Client) TopicPeers(topic string) []string
```

Returns the IDs of the peers GossipSub currently has in `topic`, or `nil` if this client has not joined it. Use it to alert when a known peer is connected (see `PeerAddrs`) but missing from a topic. It is not part of `Client`, so reach it through the `TopicPeerLister` interface: `client.(p2p.TopicPeerLister).TopicPeers(topic)`.

**BlockAddr / BlockSubnet / BlockPeer**

```go
func (c *Client) BlockAddr(ip net.IP) error
func (c *Client) UnblockAddr(ip net.IP) error
func (c *Client) BlockSubnet(ipnet *net.IPNet) error
func (c *Client) UnblockSubnet(ipnet *net.IPNet) error
func (c *Client) BlockPeer(peerID string) error
func (c *Client) UnblockPeer(peerID string) error
```

Enforce a ban list at connection admission rather than only on the message path. A block refuses new connections in both directions, dialed in or out, and closes the open connections it matches: `BlockAddr` those whose remote IP is `ip` (an IPv4 address and its IPv4-mapped IPv6 form are the same), `BlockSubnet` those whose remote IP is inside `ipnet` (host bits are ignored), `BlockPeer` every connection to that peer on any address. A connection whose handshake was already under way when the block was added is closed as soon as it completes.

These rules govern who this node is connected to, not whose messages it sees: GossipSub relays messages, so a blocked peer's messages can still arrive through other neighbours. A relayed connection's remote address is the relay's, so an IP or subnet rule that covers a relay drops every connection through it, and a host that comes in through a relay is refused only by `BlockPeer`.

Rules live in memory and are lost on `Close`; a caller that persists its ban list re-applies it after `NewClient`. `UnblockSubnet` removes only the exact rule given; it does not split a wider one. While `AllowPrivateIPs` is false the private, loopback and link-local ranges are built-in rules on the same gater, and no unblock call lifts them. Invalid input returns `ErrInvalidIP`, `ErrInvalidSubnet` or an error wrapping `ErrInvalidPeerID`. All six are safe for concurrent use and after `Close`. For admission rules that a ban list can't express, see `ConnectionGater` under **Custom Connection Gating and Dropping Peers**.

**GetID**

```go
func (c *Client) GetID() string
```

Returns this peer's ID as a string.

**GetPrivateKeyHex**

```go
func (c *Client) GetPrivateKeyHex() (string, error)
```

Returns the hex-encoded private key for this peer. This can be saved and used in `Config.PrivateKey` to maintain the same peer ID across restarts.

**Close**

```go
func (c *Client) Close() error
```

Shuts down the client and releases all resources.

</details>

<details>
<summary><strong>Data Types</strong></summary>
<br/>

**Message**

```go
type Message struct {
    Topic     string    // Topic this message was received on
    From      string    // Sender's name, as sanitized by the receiver (printable, at most 64 bytes)
    FromID    string    // Sender's peer ID
    Data      []byte    // Message payload
    Timestamp time.Time // When the message was received
}
```

**PeerInfo**

```go
type PeerInfo struct {
    ID    string   // Peer ID
    Name  string   // Peer name (if known), as sanitized by the receiver (printable, at most 64 bytes)
    Addrs []string // Peer addresses
}
```

</details>

</details>

<br/>

<details>
<summary><strong><code>Development Build Commands</code></strong></summary>
<br/>

Get the [MAGE-X](https://github.com/mrz1836/mage-x) build tool for development:
```shell script
go install github.com/mrz1836/mage-x/cmd/magex@latest
```

View all build commands

```bash script
magex help
```

</details>

<details>
<summary><strong>Repository Features</strong></summary>
<br/>

This repository includes 25+ built-in features covering CI/CD, security, code quality, developer experience, and community tooling.

**[View the full Repository Features list →](.github/docs/repository-features.md)**

</details>

<details>
<summary><strong><code>Library Deployment</code></strong></summary>
<br/>

This project uses [goreleaser](https://github.com/goreleaser/goreleaser) for streamlined binary and library deployment to GitHub. To get started, install it via:

```bash
brew install goreleaser
```

The release process is defined in the [.goreleaser.yml](.goreleaser.yml) configuration file.


Then create and push a new Git tag using:

```bash
magex version:bump push=true bump=patch branch=main
```

This process ensures consistent, repeatable releases with properly versioned artifacts and citation metadata.

</details>

<details>
<summary><strong><code>Pre-commit Hooks</code></strong></summary>
<br/>

Set up the Go-Pre-commit System to run the same formatting, linting, and tests defined in [AGENTS.md](.github/AGENTS.md) before every commit:

```bash
go install github.com/mrz1836/go-pre-commit/cmd/go-pre-commit@latest
go-pre-commit install
```

The system is configured via modular [environment files](.github/env/README.md) and provides 17x faster execution than traditional Python-based pre-commit hooks. See the [complete documentation](http://github.com/mrz1836/go-pre-commit) for details.

</details>

<details>
<summary><strong>GitHub Workflows</strong></summary>
<br/>

All workflows are driven by modular configuration in [`.github/env/`](.github/env/README.md) — no YAML editing required.

**[View all workflows and the control center →](.github/docs/workflows.md)**

</details>

<details>
<summary><strong><code>Updating Dependencies</code></strong></summary>
<br/>

To update all dependencies (Go modules, linters, and related tools), run:

```bash
magex deps:update
```

This command ensures all dependencies are brought up to date in a single step, including Go modules and any tools managed by [MAGE-X](https://github.com/mrz1836/mage-x). It is the recommended way to keep your development environment and CI in sync with the latest versions.

</details>

<br/>

## 🔧 How It Works

<details>
<summary><strong>Peer Discovery, NAT Traversal, and Message Routing</strong></summary>
<br/>

**Peer Discovery**

The library uses multiple discovery mechanisms:
- **DHT**: Advertises topics on this library's own distributed hash table, reached through your bootstrap peers (see "The DHT" under API Reference)
- **mDNS**: Discovers peers on the local network
- **Peer Cache**: Persists peer information to disk for faster reconnection across restarts

**NAT Traversal**

Automatically handles NAT traversal through:
- **Hole Punching**: Attempts direct connections between NAT'd peers
- **Relay**: Falls back to relay connections when direct connections fail
- **UPnP/NAT-PMP**: Automatically configures port forwarding when possible

**Message Routing**

Uses GossipSub for efficient topic-based message propagation:
- Messages are distributed using an optimized gossip protocol
- Reduces bandwidth while maintaining reliability
- Automatically handles peer mesh management and scoring

</details>

<br/>

## 🧪 Examples & Tests

All unit tests and [examples](cmd/example) run via [GitHub Actions](https://github.com/bsv-blockchain/go-p2p-message-bus/actions) and use [Go version 1.24.x](https://go.dev/doc/go1.24). View the [configuration file](.github/workflows/fortress.yml).

Run all tests (fast):

```bash script
magex test
```

Run all tests with race detector (slower):
```bash script
magex test:race
```

<details>
<summary><strong><code>Running the Example</code></strong></summary>
<br/>

See [cmd/example/main.go](cmd/example/main.go) for a complete working example.

To run the example, start a node on a machine with a public address:

```bash
go run ./cmd/example -name "node1" -port 4001
```

Then start another, giving it the first one's address and peer ID. The first node's startup log shows both:

```bash
go run ./cmd/example -name "node2" -bootstrap "/ip4/<node1 address>/tcp/4001/p2p/<node1 peer ID>"
```

The two nodes connect and exchange messages. The example refuses private and loopback addresses, so the address has to be a public one.

</details>

<br/>

## ⚡ Benchmarks

Run the Go benchmarks:

```bash script
magex bench
```

<br/>

## 🛠️ Code Standards
Read more about this Go project's [code standards](.github/CODE_STANDARDS.md).

<br/>

## 🤖 AI Usage & Assistant Guidelines
Read the [AI Usage & Assistant Guidelines](.github/tech-conventions/ai-compliance.md) for details on how AI is used in this project and how to interact with AI assistants.

<br/>

## 👥 Maintainers
| [<img src="https://github.com/icellan.png" height="50" alt="Siggi" />](https://github.com/icellan) | [<img src="https://github.com/galt-tr.png" height="50" alt="Galt" />](https://github.com/galt-tr) | [<img src="https://github.com/mrz1836.png" height="50" alt="MrZ" />](https://github.com/mrz1836) |
|:--------------------------------------------------------------------------------------------------:|:-------------------------------------------------------------------------------------------------:|:------------------------------------------------------------------------------------------------:|
|                                [Siggi](https://github.com/icellan)                                 |                                [Dylan](https://github.com/galt-tr)                                 |                                [MrZ](https://github.com/mrz1836)                                 |

<br/>

## 🤝 Contributing
View the [contributing guidelines](.github/CONTRIBUTING.md) and please follow the [code of conduct](.github/CODE_OF_CONDUCT.md).

### How can I help?
All kinds of contributions are welcome :raised_hands:!
The most basic way to show your support is to star :star2: the project, or to raise issues :speech_balloon:.

[![Stars](https://img.shields.io/github/stars/bsv-blockchain/go-p2p-message-bus?label=Please%20like%20us&style=social&v=1)](https://github.com/bsv-blockchain/go-p2p-message-bus/stargazers)

<br/>

## 📝 License

[![License](https://img.shields.io/badge/license-Apache--2.0-blue?style=flat&logo=springsecurity&logoColor=white)](LICENSE)
