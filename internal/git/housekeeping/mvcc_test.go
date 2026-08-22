package housekeeping

import (
	"testing"

	"github.com/stretchr/testify/require"
	"gitlab.com/gitlab-org/gitaly/v18/internal/testhelper"
)

func TestCleanMVCCGarbage(t *testing.T) {
	t.Parallel()

	ctx := testhelper.Context(t)

	t.Run("fails when ManifestsToKeep is zero", func(t *testing.T) {
		t.Parallel()

		_, err := CleanMVCCGarbage(MVCCConfig{})(ctx, nil)
		require.ErrorContains(t, err, "ManifestsToKeep must be > 0")
	})

	t.Run("succeeds with a valid configuration", func(t *testing.T) {
		t.Parallel()

		removed, err := CleanMVCCGarbage(MVCCConfig{ManifestsToKeep: 1})(ctx, nil)
		require.NoError(t, err)
		require.Zero(t, removed)
	})
}
