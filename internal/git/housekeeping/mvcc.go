package housekeeping

import (
	"context"
	"fmt"
	"time"

	"gitlab.com/gitlab-org/gitaly/v18/internal/git/localrepo"
	"gitlab.com/gitlab-org/gitaly/v18/internal/helper/duration"
)

// MVCCConfig specifies MVCC-specific housekeeping configuration.
type MVCCConfig struct {
	// ManifestsToKeep controls how many manifests should be retained, starting from
	// the most recent.
	ManifestsToKeep uint
	// ManifestMinAge specifies how old a manifest must be (in terms of
	// its mtime) to be eligible for pruning.
	ManifestMinAge duration.Duration
}

// DefaultMVCCConfig returns the default MVCC housekeeping configuration. We keep the 50 latest
// manifests, since it's unlikely that clients will be actively operating on a manifest older
// than that. Additionally, we only prune a manifest if it's at least 24 hours old, which is
// far longer than any RPC could be running.
func DefaultMVCCConfig() MVCCConfig {
	return MVCCConfig{
		ManifestsToKeep: 50,
		ManifestMinAge:  duration.Duration(24 * time.Hour),
	}
}

// CleanMVCCGarbage returns a CleanupRepoFunc which performs garbage collection of MVCC
// artifacts and reports the number of removed entries.
func CleanMVCCGarbage(cfg MVCCConfig) CleanupRepoFunc {
	return func(ctx context.Context, repo *localrepo.Repo) (int, error) {
		if cfg.ManifestsToKeep == 0 {
			return 0, fmt.Errorf("ManifestsToKeep must be > 0")
		}

		return 0, nil
	}
}
