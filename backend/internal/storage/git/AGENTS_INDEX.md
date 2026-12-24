# Git repositories: exec and go-git backends, root repo submodules, workspace history and recovery

Generated from first-line comments by `scripts/update_agents_file_index.py`. Do not edit below the heading.

- `exec_repo.go`: Implements Repository using os/exec git commands.
- `exec_repo_test.go`: Tests exec-backed pull merges and conflicts, Git failures, and completion of automatic maintenance.
- `fifo_other_test.go`: Skips tests that need named pipes on platforms without them.
- `fifo_unix_test.go`: Creates named pipes for tests that block Git through a FIFO.
- `git.go`: Defines git repositories, their manager, pull conflicts, and bounded saved-file version identities.
- `git_test.go`: Tests for Git operations.
- `gogit_repo.go`: Implements Repository using go-git (pure Go, no git binary dependency).
- `gogit_repo_test.go`: Tests error preservation and cancellation through go-git's filesystem boundaries.
- `root_repo.go`: Manages the root data directory as a git repo with workspace submodules.
- `root_repo_test.go`: Tests for root repository management.
- `workspace_index_test.go`: Tests recovery preserves conflicts and literal, scoped staged changes.
- `workspace_repo.go`: Owns saved workspace history outcomes, scoped reconciliation, and recovery lifecycle.
- `workspace_repo_test.go`: Tests saved workspace mutations and scoped, owner-canceled history recovery.
- `workspace_submodule_test.go`: Tests workspace history ownership after root submodule registration.
