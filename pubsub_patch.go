package p2p

import "runtime/debug"

const (
	pubsubModule        = "github.com/libp2p/go-libp2p-pubsub"
	patchedPubsubModule = "github.com/bsv-blockchain/go-libp2p-pubsub"
)

// pubsubPatched reports whether the binary uses the patched pubsub fork. A
// replace in this module's go.mod does not reach the application that imports
// it, so the application must add the same replace; see the README.
func pubsubPatched(info *debug.BuildInfo) bool {
	if info == nil {
		return false
	}

	for _, dep := range info.Deps {
		if dep.Path == pubsubModule {
			return dep.Replace != nil && dep.Replace.Path == patchedPubsubModule
		}
	}

	return false
}

// warnIfPubsubUnpatched logs a warning when the binary uses stock pubsub, so an
// application that missed the replace finds out at startup rather than after
// a rolling restart drops a peer from every topic.
func warnIfPubsubUnpatched(log logger) {
	info, _ := debug.ReadBuildInfo()
	if !pubsubPatched(info) {
		log.Warnf("%s is not replaced by %s: peers restarted with a fixed identity can drop out of every topic while still connected. Add the replace from this module's go.mod to the application's go.mod", pubsubModule, patchedPubsubModule)
	}
}
