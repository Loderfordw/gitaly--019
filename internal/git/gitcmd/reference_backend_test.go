package gitcmd_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"gitlab.com/gitlab-org/gitaly/v18/internal/git"
	"gitlab.com/gitlab-org/gitaly/v18/internal/git/gitcmd"
	"gitlab.com/gitlab-org/gitaly/v18/internal/gitaly/storage/mode"
	"gitlab.com/gitlab-org/gitaly/v18/internal/testhelper"
)

func TestDetectReferenceBackend(t *testing.T) {
	t.Parallel()

	ctx := testhelper.Context(t)

	for _, tc := range []struct {
		desc            string
		config          string
		expectedBackend git.ReferenceBackend
		expectedErr     string
	}{
		{
			desc: "no refstorage defaults to files",
			config: `
[core]
repositoryformatversion = 1
`,
			expectedBackend: git.ReferenceBackendFiles,
		},
		{
			desc: "files reference backend",
			config: `
[extensions]
refstorage = files
`,
			expectedBackend: git.ReferenceBackendFiles,
		},
		{
			desc: "reftable reference backend",
			config: `
[extensions]
refstorage = reftable
`,
			expectedBackend: git.ReferenceBackendReftables,
		},
		{
			desc: "mvcc reference backend",
			config: `
[extensions]
refstorage = mvcc
`,
			expectedBackend: git.ReferenceBackendMVCC,
		},
		{
			desc: "mvcc reference backend with matching object storage",
			config: `
[extensions]
refstorage = mvcc
objectstorage = mvcc
`,
			expectedBackend: git.ReferenceBackendMVCC,
		},
		{
			// The object storage extension is intentionally ignored: the reference backend
			// alone selects the Git binary, so an MVCC reference backend is detected even
			// when the object storage differs.
			desc: "mvcc reference backend ignores object storage",
			config: `
[extensions]
	refstorage = mvcc
	objectstorage = files
`,
			expectedBackend: git.ReferenceBackendMVCC,
		},
		{
			desc: "when multiple extensions block defined, pick last refstorage defined in extensions",
			config: `
[extensions]
something = somewhere
refstorage = files
[extensions]
sometime = somehow
refstorage = mvcc
[core]
refstorage = files
`,
			expectedBackend: git.ReferenceBackendMVCC,
		},
		{
			desc: "when multiple extensions block defined, pick last refstorage defined  in extensions (case insensitive)",
			config: `
[extensions]
something = somewhere
refstorage = files
[EXTENSIONS]
sometime = somehow
refstorage = mvcc
[core]
refstorage = files
`,
			expectedBackend: git.ReferenceBackendMVCC,
		},
		{
			desc: "an empty extensions block at the end should be tolerated by the parser",
			config: `
[extensions]
something = somewhere
refstorage = files
[EXTENSIONS]
sometime = somehow
refstorage = mvcc
[extensions]


`,
			expectedBackend: git.ReferenceBackendMVCC,
		},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()

			repoPath := testhelper.TempDir(t)
			require.NoError(t, os.WriteFile(filepath.Join(repoPath, "config"), []byte(tc.config), mode.File))

			backend, err := gitcmd.DetectReferenceBackend(ctx, repoPath)
			if tc.expectedErr != "" {
				require.EqualError(t, err, tc.expectedErr)
				return
			}

			require.NoError(t, err)
			require.Equal(t, tc.expectedBackend, backend)
		})
	}

	t.Run("missing config file", func(t *testing.T) {
		t.Parallel()

		_, err := gitcmd.DetectReferenceBackend(ctx, testhelper.TempDir(t))
		require.ErrorContains(t, err, "open:")
	})
}
