package mvcc_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gitlab.com/gitlab-org/gitaly/v18/internal/git"
	"gitlab.com/gitlab-org/gitaly/v18/internal/git/gitcmd"
	"gitlab.com/gitlab-org/gitaly/v18/internal/git/gittest"
	"gitlab.com/gitlab-org/gitaly/v18/internal/git/mvcc"
	"gitlab.com/gitlab-org/gitaly/v18/internal/gitaly/config"
	"gitlab.com/gitlab-org/gitaly/v18/internal/testhelper"
	"gitlab.com/gitlab-org/gitaly/v18/internal/testhelper/testcfg"
)

func TestMVCCCache(t *testing.T) {
	gittest.SkipWithoutMVCCGit(t)

	commitFile := func(cfg config.Cfg, repoPath, fileName, content string) git.ObjectID {
		return gittest.WriteCommit(t, cfg, repoPath,
			gittest.WithBranch("main"),
			gittest.WithMessage("First commit"),
			gittest.WithTreeEntries(
				gittest.TreeEntry{
					Mode:    "100644",
					Path:    fileName,
					Content: content,
				},
			),
		)
	}

	setMvccEnv := func(mc *mvcc.LocalCache) {
		for _, env := range mc.Environment() {
			t.Setenv(env.Name, env.Value)
		}
	}

	ctx := testhelper.Context(t)
	ctx = gitcmd.ContextWithReferenceBackend(ctx, git.ReferenceBackendMVCC)

	cfg := testcfg.Build(t)

	// Create an MVCC repository
	_, fullRepoPath := gittest.CreateRepository(t, ctx, cfg, gittest.CreateRepositoryConfig{
		ReferenceBackend:       git.ReferenceBackendMVCC,
		SkipCreationViaService: true,
	})

	// Make sure it has the MVCC backend
	backend, err := gitcmd.DetectReferenceBackend(ctx, fullRepoPath)
	require.NoError(t, err)
	require.Equal(t, git.ReferenceBackendMVCC, backend)

	// Localize repo on disk
	repoDir := cfg.Storages[0].Path
	relativePath, ok := strings.CutPrefix(fullRepoPath, repoDir)
	require.True(t, ok)

	// Create a LocalStorage since we are going to run tests against a repository
	// that stores all MVCC artifacts on disk.
	rs := mvcc.NewLocalStorage(repoDir)

	// Commit on the repo and fetch latest manifest pointer
	firstCommit := commitFile(cfg, fullRepoPath, "README.md", "This is a README file")
	p1, err := rs.ReadManifestPointer(ctx, relativePath)
	require.NoError(t, err)

	// Commit a second time and fetch latest manifest pointer
	secondCommit := commitFile(cfg, fullRepoPath, "README.md", "This is a README file with more stuff")
	p2, err := rs.ReadManifestPointer(ctx, relativePath)
	require.NoError(t, err)

	// Make sure our two commits are different and that the second one updated the manifest pointer
	require.NotEqual(t, firstCommit, secondCommit)
	require.NotEqual(t, p1, p2)

	testCases := []struct {
		name string
		run  func(ctx context.Context)
	}{
		{
			name: "a read-only RPC with no pinned hash should set GIT_MVCC_MANIFEST to latest",
			run: func(ctx context.Context) {
				mc := mvcc.NewLocalCache(rs, cfg.RuntimeDir, repoDir, relativePath, true)
				mc.Prepare(ctx)
				require.NoError(t, mc.WaitUntilReady(ctx))

				require.Len(t, mc.Environment(), 1)
				require.Equal(t, mc.Environment()[0].String(), fmt.Sprintf("GIT_MVCC_MANIFEST=%s", p2))

				setMvccEnv(mc)
				out := gittest.Exec(t, cfg, "-C", filepath.Join(repoDir, relativePath), "rev-parse", "main")
				ref := strings.TrimSpace(string(out))
				require.Equal(t, secondCommit.String(), ref)
			},
		},
		{
			name: "a read-only RPC with a pinned hash should set GIT_MVCC_MANIFEST to said hash",
			run: func(ctx context.Context) {
				mc := mvcc.NewLocalCache(rs, cfg.RuntimeDir, repoDir, relativePath, true)

				// Here we prepare the cache with manifest pointer p1
				mc.PrepareWithManifest(ctx, p1)
				require.NoError(t, mc.WaitUntilReady(ctx))

				envs := mc.Environment()
				require.Len(t, envs, 1)
				require.Equal(t, envs[0].String(), fmt.Sprintf("GIT_MVCC_MANIFEST=%s", p1))

				setMvccEnv(mc)
				out := gittest.Exec(t, cfg, "-C", filepath.Join(repoDir, relativePath), "rev-parse", "main")
				ref := strings.TrimSpace(string(out))
				require.Equal(t, firstCommit.String(), ref)
			},
		},
		{
			name: "a write only RPC with no pinned hash should set GIT_MVCC_MANIFEST_PATH to latest",
			run: func(ctx context.Context) {
				mc := mvcc.NewLocalCache(rs, cfg.RuntimeDir, repoDir, relativePath, false)

				// Here we prepare the cache with the latest manifest pointer (p2)
				mc.Prepare(ctx)
				require.NoError(t, mc.WaitUntilReady(ctx))

				envs := mc.Environment()
				require.Len(t, envs, 1)
				require.Equal(t, envs[0].String(), fmt.Sprintf("GIT_MVCC_MANIFEST_PATH=%s", mc.ManifestPath()))

				// Validate that the manifest path points to an existing file that contains
				// the expected pointer
				manifestPointerContent, err := os.ReadFile(mc.ManifestPath())
				require.NoError(t, err)
				require.Equal(t, string(manifestPointerContent), p2)

				// Validate that the manifest reference in the pointer exists on disk
				manifestFilePath := filepath.Join(repoDir, relativePath, "mvcc", "manifests", p2)
				manifestFile, err := os.ReadFile(manifestFilePath)
				require.NoError(t, err)

				// Validate it is a valid Manifest
				_, err = mvcc.ParseManifest(manifestFile)
				require.NoError(t, err)
			},
		},
		{
			name: "a write only RPC with a pinned hash should set GIT_MVCC_MANIFEST_PATH to said hash",
			run: func(ctx context.Context) {
				mc := mvcc.NewLocalCache(rs, cfg.RuntimeDir, repoDir, relativePath, false)

				// Here we prepare the cache with manifest pointer p1
				mc.PrepareWithManifest(ctx, p1)
				require.NoError(t, mc.WaitUntilReady(ctx))

				envs := mc.Environment()
				require.Len(t, envs, 1)
				require.Equal(t, envs[0].String(), fmt.Sprintf("GIT_MVCC_MANIFEST_PATH=%s", mc.ManifestPath()))

				// Validate that the manifest path points to an existing file that contains
				// the expected pointer
				manifestPointerContent, err := os.ReadFile(mc.ManifestPath())
				require.NoError(t, err)
				require.Equal(t, string(manifestPointerContent), p1)

				// Validate that the manifest reference in the pointer exists on disk
				manifestFilePath := filepath.Join(repoDir, relativePath, "mvcc", "manifests", p1)
				manifestFile, err := os.ReadFile(manifestFilePath)
				require.NoError(t, err)

				// Validate it is a valid Manifest
				_, err = mvcc.ParseManifest(manifestFile)
				require.NoError(t, err)
			},
		},
		{
			name: "a pinned hash that does not exist should return an error",
			run: func(ctx context.Context) {
				mc := mvcc.NewLocalCache(rs, cfg.RuntimeDir, repoDir, relativePath, false)

				// Here we prepare the cache with manifest pointer p1
				mc.PrepareWithManifest(ctx, "abcd")
				require.Error(t, mc.WaitUntilReady(ctx))
			},
		},
		{
			name: "cleanup removes the temp manifest pointer file of a mutator RPC",
			run: func(ctx context.Context) {
				mc := mvcc.NewLocalCache(rs, cfg.RuntimeDir, repoDir, relativePath, false)
				mc.Prepare(ctx)
				require.NoError(t, mc.WaitUntilReady(ctx))

				path := mc.ManifestPath()
				require.NotEmpty(t, path)
				require.FileExists(t, path)

				// Cleanup is the failure-path counterpart of Commit: it must remove the
				// per-RPC temp pointer without advancing the canonical pointer.
				mc.Cleanup()
				require.NoFileExists(t, path)
			},
		},
		{
			name: "cleanup is a no-op for a read-only RPC",
			run: func(ctx context.Context) {
				mc := mvcc.NewLocalCache(rs, cfg.RuntimeDir, repoDir, relativePath, true)
				mc.Prepare(ctx)
				require.NoError(t, mc.WaitUntilReady(ctx))

				// A read-only cache has no temp pointer file, so Cleanup must not panic
				// and must leave the manifest pointer untouched.
				require.Empty(t, mc.ManifestPath())
				mc.Cleanup()
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			tc.run(ctx)
		})
	}
}
