/**
 * [INPUT]: go-git、go-billy、当前工作区及 Git 共享目录
 * [OUTPUT]: openAppRepository，按当前工作区读取 HEAD 和索引，按共享目录读取 refs 和 objects
 * [POS]: cmd/git.go 及应用命令共用的仓库打开逻辑
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */
package cmd

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/osfs"
	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing/cache"
	gitformat "github.com/go-git/go-git/v5/plumbing/format/config"
	"github.com/go-git/go-git/v5/storage/filesystem"
	"github.com/go-git/go-git/v5/storage/filesystem/dotgit"
)

func openAppRepository(dir string, detectParents bool) (repo *git.Repository, err error) {
	slog.Debug("opening app Git repository", "detectParents", detectParents)
	defer func() {
		if err != nil {
			slog.Debug("could not open app Git repository", "missing", errors.Is(err, git.ErrRepositoryNotExists))
		}
	}()
	opts := &git.PlainOpenOptions{DetectDotGit: detectParents, EnableDotGitCommonDir: true}
	repo, err = git.PlainOpenWithOptions(dir, opts)
	if !errors.Is(err, git.ErrUnknownExtension) && !errors.Is(err, git.ErrUnsupportedExtensionRepositoryFormatVersion) {
		return repo, err
	}
	slog.Debug("checking checkout-specific Git configuration")
	return openWithWorktreeConfig(dir, detectParents, err)
}

// go-git v5 rejects extensions.worktreeConfig before it returns the storage.
// Reopen only checkouts for which the per-worktree file adds no Git behaviour.
func openWithWorktreeConfig(dir string, detectParents bool, extensionErr error) (*git.Repository, error) {
	root, dot, err := checkoutDirectories(dir, detectParents)
	if err != nil {
		return nil, err
	}

	var commonFS billy.Filesystem
	raw, err := os.ReadFile(filepath.Join(dot, "commondir"))
	switch {
	case err == nil:
		path := strings.TrimSpace(string(raw))
		if path == "" {
			return nil, git.ErrRepositoryIncomplete
		}
		commonFS = osfs.New(resolveGitPath(dot, path))
	case !errors.Is(err, os.ErrNotExist):
		return nil, err
	}
	store := filesystem.NewStorage(dotgit.NewRepositoryFilesystem(osfs.New(dot), commonFS), cache.NewObjectLRUDefault())
	cfg, err := store.Config()
	if err != nil {
		return nil, err
	}
	ext := cfg.Raw.Section("extensions")
	if !ext.HasOption("worktreeConfig") {
		return nil, extensionErr
	}
	switch strings.ToLower(ext.Option("worktreeConfig")) {
	case "true", "on", "yes", "1", "":
		if cfg.Core.IsBare || cfg.Core.Worktree != "" {
			return nil, errors.New("custom core.bare or core.worktree with worktreeConfig is unsupported; use an independent app clone")
		}
		if err := checkWorktreeConfig(filepath.Join(dot, "config.worktree")); err != nil {
			return nil, err
		}
	case "false", "off", "no", "0":
		// Git ignores the checkout-specific config when explicitly disabled.
	default:
		return nil, errors.New("invalid extensions.worktreeConfig value")
	}

	// Mask only this extension for go-git's format check, never on disk.
	// Subsequent operations use the original storer and complete configuration.
	ext.RemoveOption("worktreeConfig")
	repo, err := git.Open(&openConfigStorage{store, cfg}, osfs.New(root))
	if err != nil {
		return nil, err
	}
	repo.Storer = store
	return repo, nil
}

// checkoutDirectories resolves either a .git directory or a gitdir file.
func checkoutDirectories(dir string, detectParents bool) (string, string, error) {
	root, err := filepath.Abs(dir)
	if err != nil {
		return "", "", err
	}
	dot := filepath.Join(root, git.GitDirName)
	for {
		info, err := os.Stat(dot)
		if err == nil {
			if !info.IsDir() {
				raw, err := os.ReadFile(dot)
				if err != nil {
					return "", "", err
				}
				path, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "gitdir: ")
				if !ok || path == "" {
					return "", "", git.ErrRepositoryIncomplete
				}
				dot = resolveGitPath(root, path)
			}
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", "", err
		}
		parent := filepath.Dir(root)
		if !detectParents || parent == root {
			return "", "", git.ErrRepositoryNotExists
		}
		root = parent
		dot = filepath.Join(root, git.GitDirName)
	}

	return root, dot, nil
}

func resolveGitPath(base, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(base, path)
}

// openConfigStorage supplies a one-time configuration view for git.Open.
type openConfigStorage struct {
	*filesystem.Storage
	cfg *config.Config
}

func (s *openConfigStorage) Config() (*config.Config, error) { return s.cfg, nil }

func checkWorktreeConfig(path string) error {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	cfg := gitformat.New()
	if err := gitformat.NewDecoder(f).Decode(cfg); err != nil {
		return errors.New("cannot parse config.worktree")
	}
	for _, section := range cfg.Sections {
		if !section.IsName("codex") {
			return fmt.Errorf("unsupported Git settings in config.worktree [%s]; use an independent app clone", section.Name)
		}
	}
	return nil
}
