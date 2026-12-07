/**
 * [INPUT]: 原生 Git、隔离的本地远端及 Make 测试服务
 * [OUTPUT]: linked worktree 拉取、快进、分叉及工作区隔离回归
 * [POS]: cmd/git_worktree.go 和 app pull 的集成测试
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */
package cmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-git/go-git/v5"
)

func worktreeGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestPullLinkedWorktree(t *testing.T) {
	for _, variant := range []string{"standard", "codex"} {
		t.Run(variant, func(t *testing.T) {
			t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
			t.Setenv("HOME", t.TempDir())
			enterAppDir(t, "myapp")
			main, err := os.Getwd()
			if err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, filepath.Join(main, "code.txt"), []byte("v1"))
			worktreeGit(t, main, "init", "-b", "main")
			worktreeGit(t, main, "add", ".")
			worktreeGit(t, main, "commit", "-m", "initial")
			base := worktreeGit(t, main, "rev-parse", "HEAD")
			dir := filepath.Join(t.TempDir(), "linked worktree")
			worktreeGit(t, main, "worktree", "add", "-b", "feature", dir)
			if variant == "codex" {
				worktreeGit(t, main, "config", "core.repositoryFormatVersion", "1")
				worktreeGit(t, main, "config", "extensions.worktreeConfig", "true")
				worktreeGit(t, dir, "config", "--worktree", "codex.localenvironmentconfigpath", "sample")
			}

			bare := newBareRemote(t)
			worktreeGit(t, main, "push", bare, "HEAD:refs/heads/main")
			teammate := filepath.Join(t.TempDir(), "teammate")
			worktreeGit(t, main, "clone", "-b", "main", bare, teammate)
			advance := func(content string) string {
				writeTestFile(t, filepath.Join(teammate, "code.txt"), []byte(content))
				worktreeGit(t, teammate, "commit", "-am", content)
				worktreeGit(t, teammate, "push", "origin", "main")
				return worktreeGit(t, teammate, "rev-parse", "HEAD")
			}
			next := advance("v2")
			chdir(t, dir)
			saveDefaultToken(t)
			stubMetaServer(t, newAppExistsMeta(t).URL)
			t.Setenv(EnvRepoServerURL, newMockRepoServer(t).URL)
			original := gitCloneFunc
			t.Cleanup(func() { gitCloneFunc = original })
			calls := 0
			gitCloneFunc = func(repo *git.Repository, url, token string) (cloneResult, error) {
				calls++
				return cloneDeployBranch(repo, bare, token)
			}
			if got := worktreeGit(t, dir, "status", "--porcelain"); got != "" {
				t.Fatal(got)
			}
			if err := runPull(); err != nil {
				t.Fatal(err)
			}
			check := func(where, ref, want string) {
				t.Helper()
				if got := worktreeGit(t, where, "rev-parse", ref); got != want {
					t.Fatalf("%s in %s = %s, want %s", ref, where, got, want)
				}
			}
			check(dir, "HEAD", next)
			check(dir, "make/main", next)
			check(main, "HEAD", base)
			if worktreeGit(t, dir, "branch", "--show-current") != "feature" || readFile(t, filepath.Join(main, "code.txt")) != "v1" || readFile(t, filepath.Join(dir, "code.txt")) != "v2" || worktreeGit(t, dir, "status", "--porcelain") != "" || worktreeGit(t, main, "status", "--porcelain") != "" {
				t.Fatal("worktree isolation or checkout failed")
			}
			r, err := openRepo()
			if err != nil {
				t.Fatal(err)
			}
			if err := assertDeployable(r); err != nil {
				t.Fatal(err)
			}

			for _, dirty := range []string{"unstaged", "staged", "untracked"} {
				path := "code.txt"
				if dirty == "untracked" {
					path = "new.txt"
				}
				writeTestFile(t, path, []byte("wip"))
				if dirty == "staged" {
					worktreeGit(t, dir, "add", path)
				}
				if err := runPull(); err == nil || !strings.Contains(err.Error(), "uncommitted") || calls != 1 || readFile(t, path) != "wip" {
					t.Fatalf("%s gate, fetches=%d, error=%v", dirty, calls, err)
				}
				if dirty == "untracked" {
					if err := os.Remove(path); err != nil {
						t.Fatal(err)
					}
				} else {
					worktreeGit(t, dir, "restore", "--staged", "--worktree", path)
				}
			}
			writeTestFile(t, "code.txt", []byte("local"))
			worktreeGit(t, dir, "commit", "-am", "local")
			local := worktreeGit(t, dir, "rev-parse", "HEAD")
			next = advance("v3")
			if err := runPull(); err == nil || !strings.Contains(err.Error(), "diverged") {
				t.Fatalf("expected divergence, got %v", err)
			}
			check(dir, "HEAD", local)
			check(dir, "make/main", next)
			check(main, "HEAD", base)
			if readFile(t, "code.txt") != "local" {
				t.Fatal("local commit overwritten")
			}
			if variant == "codex" {
				if worktreeGit(t, dir, "config", "--get", "extensions.worktreeConfig") != "true" || worktreeGit(t, dir, "config", "--worktree", "--get", "codex.localenvironmentconfigpath") != "sample" {
					t.Fatal("Git configuration changed")
				}
				worktreeGit(t, dir, "config", "--worktree", "core.sparseCheckout", "true")
				if err := runPull(); err == nil || !strings.Contains(err.Error(), "config.worktree") || calls != 2 {
					t.Fatalf("unsupported config must stop before fetch: %v", err)
				}
			}
		})
	}
}

// A linked checkout and its primary checkout share extensions.worktreeConfig.
func TestWorktreeConfigSharedWithPrimary(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	worktreeGit(t, dir, "init", "-b", "main")
	worktreeGit(t, dir, "commit", "--allow-empty", "-m", "initial")
	worktreeGit(t, dir, "config", "core.repositoryFormatVersion", "1")
	worktreeGit(t, dir, "config", "extensions.worktreeConfig", "true")
	linked := filepath.Join(t.TempDir(), "linked")
	worktreeGit(t, dir, "worktree", "add", "-b", "feature", linked)
	for _, format := range []string{"0", "1"} {
		worktreeGit(t, dir, "config", "core.repositoryFormatVersion", format)
		for _, root := range []string{dir, linked} {
			repo, err := openAppRepository(root, false)
			if err != nil {
				t.Fatalf("format %s, %s: %v", format, root, err)
			}
			if err := assertDeployable(repo); err != nil {
				t.Fatal(err)
			}
		}
	}
	worktreeGit(t, dir, "config", "extensions.other", "true")
	if _, err := openAppRepository(linked, false); err == nil || !strings.Contains(err.Error(), "other") {
		t.Fatalf("unknown extension should still be rejected: %v", err)
	}
}
