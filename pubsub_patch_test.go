package p2p

import (
	"runtime/debug"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPubsubPatched(t *testing.T) {
	stock := &debug.Module{Path: pubsubModule, Version: "v0.19.0"}
	other := &debug.Module{Path: pubsubModule, Replace: &debug.Module{Path: "example.com/other"}}
	patched := &debug.Module{Path: pubsubModule, Replace: &debug.Module{Path: patchedPubsubModule}}

	assert.False(t, pubsubPatched(nil))
	assert.False(t, pubsubPatched(&debug.BuildInfo{}))
	assert.False(t, pubsubPatched(&debug.BuildInfo{Deps: []*debug.Module{stock}}))
	assert.False(t, pubsubPatched(&debug.BuildInfo{Deps: []*debug.Module{other}}))
	assert.True(t, pubsubPatched(&debug.BuildInfo{Deps: []*debug.Module{patched}}))
}

// This module's own test binary must build against the fork; if the replace is
// dropped or renamed, the warning would fire for every consumer.
func TestPubsubPatchedInThisBuild(t *testing.T) {
	info, ok := debug.ReadBuildInfo()
	require.True(t, ok)
	assert.True(t, pubsubPatched(info))
}
