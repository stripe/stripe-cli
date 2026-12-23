package cmd

import (
	"errors"
	"io"
	"os"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stripe/stripe-cli/pkg/errorcategory"
)

func TestDetectShell(t *testing.T) {
	tests := []struct {
		name     string
		envValue string
		expected string
	}{
		{
			name:     "detects bash from /bin/bash",
			envValue: "/bin/bash",
			expected: "bash",
		},
		{
			name:     "detects zsh from /bin/zsh",
			envValue: "/bin/zsh",
			expected: "zsh",
		},
		{
			name:     "detects fish from /usr/bin/fish",
			envValue: "/usr/bin/fish",
			expected: "fish",
		},
		{
			name:     "detects fish from /opt/homebrew/bin/fish",
			envValue: "/opt/homebrew/bin/fish",
			expected: "fish",
		},
		{
			name:     "detects bash even when path contains fish",
			envValue: "/home/fishing/bin/bash",
			expected: "bash",
		},
		{
			name:     "detects zsh even when path contains fish",
			envValue: "/home/shellfish/bin/zsh",
			expected: "zsh",
		},
		{
			name:     "does not false-positive on fish in directory name",
			envValue: "/home/shellfish/bin/csh",
			expected: "",
		},
		{
			name:     "returns empty string for unknown shell",
			envValue: "/bin/csh",
			expected: "",
		},
		{
			name:     "returns empty string when SHELL is empty",
			envValue: "",
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("SHELL", tt.envValue)
			result := detectShell()
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestSelectShellErrors(t *testing.T) {
	t.Run("explicit unsupported shell produces unsupported error", func(t *testing.T) {
		err := selectShell("powershell", true)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unsupported shell")
		assert.Contains(t, err.Error(), "powershell")
	})

	t.Run("empty shell with no SHELL env produces auto-detect error", func(t *testing.T) {
		t.Setenv("SHELL", "")
		err := selectShell("", true)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--shell")
	})
}

func TestSelectShellWriteToStdout(t *testing.T) {
	// rootCmd must be initialized for Cobra's completion generation to work.
	// The init() function in root.go sets this up.
	shells := []string{"bash", "zsh", "fish"}

	for _, shell := range shells {
		t.Run(shell, func(t *testing.T) {
			t.Chdir(t.TempDir())
			require.NoError(t, selectShell(shell, true))
			entries, err := os.ReadDir(".")
			require.NoError(t, err)
			assert.Empty(t, entries)
		})
	}
}

func TestSelectShellAutoDetectsFish(t *testing.T) {
	t.Setenv("SHELL", "/usr/bin/fish")
	err := selectShell("", true)
	assert.NoError(t, err)
}

func TestGenShellCreatesFile(t *testing.T) {
	tests := []struct {
		name         string
		genFunc      func(bool, bool) error
		filename     string
		contentMatch string
	}{
		{
			name:         "bash",
			genFunc:      genBash,
			filename:     "stripe-completion.bash",
			contentMatch: "bash completion",
		},
		{
			name:         "zsh",
			genFunc:      genZsh,
			filename:     "stripe-completion.zsh",
			contentMatch: "zsh completion",
		},
		{
			name:         "fish",
			genFunc:      genFish,
			filename:     "stripe.fish",
			contentMatch: "fish completion for stripe",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Run("create and regenerate", func(t *testing.T) {
				t.Chdir(t.TempDir())
				err := tt.genFunc(false, false)
				require.NoError(t, err)

				content, err := os.ReadFile(tt.filename)
				require.NoError(t, err)
				assert.NotEmpty(t, content)
				assert.Contains(t, string(content), tt.contentMatch)

				// A new script gets the same umask-governed mode as any other new file.
				require.NoError(t, os.WriteFile("reference", nil, 0o666))
				assert.Equal(t, fileMode(t, "reference"), fileMode(t, tt.filename))
				require.NoError(t, os.Remove("reference"))

				require.NoError(t, os.WriteFile(tt.filename, []byte("previous script"), 0o600))
				require.NoError(t, os.Chmod(tt.filename, 0o640))
				previousMode := fileMode(t, tt.filename)
				require.NoError(t, tt.genFunc(false, false))
				updated, err := os.ReadFile(tt.filename)
				require.NoError(t, err)
				assert.Contains(t, string(updated), tt.contentMatch)
				assert.Equal(t, previousMode, fileMode(t, tt.filename))

				entries, err := os.ReadDir(".")
				require.NoError(t, err)
				assert.Len(t, entries, 1)
			})

			t.Run("refuses symlink output", func(t *testing.T) {
				t.Chdir(t.TempDir())
				if err := os.Symlink("unused", tt.filename); err != nil {
					if runtime.GOOS == "windows" {
						t.Skipf("creating symlinks requires extra privileges on Windows: %v", err)
					}
					require.NoError(t, err)
				}
				err := tt.genFunc(false, false)
				require.ErrorContains(t, err, "symlink")
				require.ErrorContains(t, err, "`--write-to-stdout`")
				target, err := os.Readlink(tt.filename)
				require.NoError(t, err)
				assert.Equal(t, "unused", target)
				assert.NoFileExists(t, "unused")
			})
		})
	}
}

func fileMode(t *testing.T, name string) os.FileMode {
	t.Helper()
	info, err := os.Stat(name)
	require.NoError(t, err)
	return info.Mode().Perm()
}

func TestWriteCompletionFilePreservesPreviousScriptOnError(t *testing.T) {
	t.Chdir(t.TempDir())
	const filename = "script"
	require.NoError(t, os.WriteFile(filename, []byte("previous script"), 0o600))
	generationErr := errors.New("generation failed")
	err := writeCompletionFile(filename, func(w io.Writer) error {
		_, err := io.WriteString(w, "partial script")
		require.NoError(t, err)
		return generationErr
	})
	require.ErrorIs(t, err, generationErr)
	content, err := os.ReadFile(filename)
	require.NoError(t, err)
	assert.Equal(t, "previous script", string(content))
	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	assert.Len(t, entries, 1)
}

func TestWriteCompletionFileCategorizesRenameError(t *testing.T) {
	t.Chdir(t.TempDir())
	const filename = "script"
	require.NoError(t, os.Mkdir(filename, 0o755))
	err := writeCompletionFile(filename, func(w io.Writer) error {
		_, err := io.WriteString(w, "script")
		return err
	})
	require.Error(t, err)
	category, ok := errorcategory.Get(err)
	require.True(t, ok)
	assert.Equal(t, errorcategory.Filesystem, category)
	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	assert.Len(t, entries, 1)
}
