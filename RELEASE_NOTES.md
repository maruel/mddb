# Pending mddb release notes

## Fixes

- On a phone, the page drawer closes when you open the version history of the current page, instead of covering it.

## Performance

- Recording an account or workspace change in the data directory's Git history slows down much less as workspaces
  accumulate: with 200 workspaces, a commit takes 5.5 ms instead of 18.5 ms.

## Upgrade steps

- If you customized the data directory's own Git repository, commits there now run with `.git` as the current directory
  and work tree. mddb installs no hooks and configures no signing; workspace repositories are unchanged.
  - Make a relative `core.hooksPath` or `user.signingkey` in its `.git/config` absolute. Otherwise Git skips the hooks
    silently, or fails every commit that it must sign.
  - Change any hook that reads or stages work tree files. Git reports every tracked file as deleted there, so a hook
    that runs `git add -u` would commit their deletion.
