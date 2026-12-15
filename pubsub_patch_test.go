package p2p

import (
	"encoding/json"
	"os"
	"os/exec"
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

// This module's own build must resolve pubsub to the fork; if the replace is
// dropped or renamed, the warning would fire for every consumer.
//
// The module graph is read with `go list` rather than debug.ReadBuildInfo:
// test binaries built by Go 1.26 carry no dependency list, so the build info
// is empty there and could not tell a patched build from a stock one.
func TestPubsubPatchedInThisBuild(t *testing.T) {
	out, err := exec.CommandContext(t.Context(), "go", "list", "-m", "-json", pubsubModule).Output()
	require.NoError(t, err)

	var mod debug.Module
	require.NoError(t, json.Unmarshal(out, &mod))
	assert.True(t, pubsubPatched(&debug.BuildInfo{Deps: []*debug.Module{&mod}}))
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
