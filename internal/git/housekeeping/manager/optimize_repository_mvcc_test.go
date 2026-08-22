package manager

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"gitlab.com/gitlab-org/gitaly/v18/internal/git/gittest"
	"gitlab.com/gitlab-org/gitaly/v18/internal/git/housekeeping"
	"gitlab.com/gitlab-org/gitaly/v18/internal/git/localrepo"
	"gitlab.com/gitlab-org/gitaly/v18/internal/git/stats"
	gitalycfg "gitlab.com/gitlab-org/gitaly/v18/internal/gitaly/config"
	gitalycfgprom "gitlab.com/gitlab-org/gitaly/v18/internal/gitaly/config/prometheus"
	"gitlab.com/gitlab-org/gitaly/v18/internal/testhelper"
	"gitlab.com/gitlab-org/gitaly/v18/internal/testhelper/testcfg"
)

func TestOptimizeRepository_mvccGarbageCleanup(t *testing.T) {
	t.Parallel()

	ctx := testhelper.Context(t)

	createRepo := func(t *testing.T, cfg gitalycfg.Cfg) *localrepo.Repo {
		repoProto, _ := gittest.CreateRepository(t, ctx, cfg, gittest.CreateRepositoryConfig{
			SkipCreationViaService: true,
		})
		return localrepo.NewTestRepo(t, cfg, repoProto)
	}

	strategyConstructor := func(strategy mockOptimizationStrategy) OptimizeRepositoryOption {
		return WithOptimizationStrategyConstructor(
			func(stats.RepositoryInfo) housekeeping.OptimizationStrategy {
				return strategy
			},
		)
	}

	// cleanedMVCCGarbage reports whether the MVCC cleanup ran as part of the stale data
	// cleanup, since it produces a log.
	cleanedMVCCGarbage := func(hook testhelper.LoggerHook) bool {
		for _, entry := range hook.AllEntries() {
			if _, ok := entry.Data["stale_data.mvcc"]; ok {
				return true
			}
		}
		return false
	}

	t.Run("runs when the caller opts in and the strategy enables it", func(t *testing.T) {
		t.Parallel()

		cfg := testcfg.Build(t)
		repo := createRepo(t, cfg)

		logger := testhelper.NewLogger(t)
		hook := testhelper.AddLoggerHook(logger)
		manager := New(gitalycfgprom.Config{}, logger, nil, nil)

		require.NoError(t, manager.OptimizeRepository(ctx, repo,
			WithMVCCGarbageCollection(),
			strategyConstructor(mockOptimizationStrategy{
				shouldRepackReferences: func(context.Context) bool { return false },
				shouldCleanMVCCGarbage: true,
				mvccCfg:                housekeeping.DefaultMVCCConfig(),
			}),
		))
		require.True(t, cleanedMVCCGarbage(hook),
			"MVCC garbage collection runs as part of the stale data cleanup")
	})

	t.Run("skipped when the caller does not opt in", func(t *testing.T) {
		t.Parallel()

		cfg := testcfg.Build(t)
		repo := createRepo(t, cfg)

		logger := testhelper.NewLogger(t)
		hook := testhelper.AddLoggerHook(logger)
		manager := New(gitalycfgprom.Config{}, logger, nil, nil)

		// The strategy enables MVCC garbage collection, but the caller does not.
		require.NoError(t, manager.OptimizeRepository(ctx, repo, strategyConstructor(mockOptimizationStrategy{
			shouldRepackReferences: func(context.Context) bool { return false },
			shouldCleanMVCCGarbage: true,
			mvccCfg:                housekeeping.DefaultMVCCConfig(),
		})))
		require.False(t, cleanedMVCCGarbage(hook),
			"MVCC garbage collection is skipped when the caller does not opt in")
	})

	t.Run("skipped when disabled by the strategy", func(t *testing.T) {
		t.Parallel()

		cfg := testcfg.Build(t)
		repo := createRepo(t, cfg)

		logger := testhelper.NewLogger(t)
		hook := testhelper.AddLoggerHook(logger)
		manager := New(gitalycfgprom.Config{}, logger, nil, nil)

		require.NoError(t, manager.OptimizeRepository(ctx, repo,
			WithMVCCGarbageCollection(),
			strategyConstructor(mockOptimizationStrategy{
				shouldRepackReferences: func(context.Context) bool { return false },
			}),
		))
		require.False(t, cleanedMVCCGarbage(hook),
			"MVCC garbage collection is skipped when the strategy disables it")
	})

	t.Run("fails when the configuration is invalid", func(t *testing.T) {
		t.Parallel()

		cfg := testcfg.Build(t)
		repo := createRepo(t, cfg)
		manager := New(gitalycfgprom.Config{}, testhelper.SharedLogger(t), nil, nil)

		require.ErrorContains(t,
			manager.OptimizeRepository(ctx, repo,
				WithMVCCGarbageCollection(),
				strategyConstructor(mockOptimizationStrategy{
					shouldRepackReferences: func(context.Context) bool { return false },
					shouldCleanMVCCGarbage: true,
				}),
			),
			"ManifestsToKeep must be > 0",
		)
	})
}
