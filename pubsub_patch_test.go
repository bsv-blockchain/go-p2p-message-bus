package p2p

import (
	"os"
	"runtime/debug"
	"strings"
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

// The README tells applications to copy the replace; it must show the same
// version as go.mod, or they pin an older fork and the warning, which checks
// only the module path, stays silent.
func TestReadmeReplaceMatchesGoMod(t *testing.T) {
	goMod, err := os.ReadFile("go.mod")
	require.NoError(t, err)
	readme, err := os.ReadFile("README.md")
	require.NoError(t, err)

	var replace string
	for _, line := range strings.Split(string(goMod), "\n") {
		if strings.HasPrefix(line, "replace "+pubsubModule+" ") {
			replace = strings.TrimSpace(line)
		}
	}

	require.NotEmpty(t, replace, "go.mod must replace %s", pubsubModule)
	assert.Contains(t, string(readme), replace, "README.md must show go.mod's pubsub replace")
}
