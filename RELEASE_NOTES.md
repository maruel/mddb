# Pending mddb release notes

## Fixes

- Security: an uploaded HTML or SVG file no longer runs scripts when someone opens it. Before, a script in it could read
  and change everything that the visitor can, even in workspaces that the uploader cannot access. The file still opens in
  the browser.
- Security: pages have a Content Security Policy, so that a script hidden in a page, a record, or an imported file does
  not run even if it gets past the filter. Uploaded scripts and style sheets do not load into pages either. Images,
  audio, and video from other sites still show. In the preview of a page's earlier version, style sheets (`<style>`) in
  its Markdown no longer apply; `style` attributes still work.
- Without a connection, mddb opens its own page again after someone opened an uploaded file. Before, the browser showed
  that file instead.
- Opened audio and video files can seek before they finish downloading.
- On Windows, the version history of a page inside another page opens. Before, it failed.
- On Windows, saving a page no longer fails because someone reads it at that moment. Moving or deleting one waits up to
  two seconds for its readers.
- On Windows, mddb no longer stops because another program deletes a directory in a workspace while mddb measures the
  storage that the workspace uses, or while an administrator opens the server statistics.
- On a phone, the page drawer closes when you open the version history of the current page, instead of covering it.
- The web interface loads on a computer whose system declares another type for scripts or styles, as a program can do
  in the Windows registry or an administrator in `/etc/mime.types`. Before, the browser refused them and the page
  stayed blank. Uploaded images, audio, video, PDF, and text data files of common formats also keep their standard type,
  in any case of the extension.
- With port 0 in `server.http`, the startup log and the default base URL use the port that the system picked.
- With an external voice gateway, a `server.base_url` of `http://localhost` without a port advertises the issuer with the
  listening port. Before, the issuer lacked the port, so it was not the address that clients use.
- A `server.base_url` of `https://localhost` stays as written, and `http://localhost` with the server on port 80 does not
  get `:80`. Before, mddb added the listening port to both in OAuth redirect URIs and email links.

## Performance

- Opening an uploaded file no longer loads all of it into the server's memory.
- Recording an account or workspace change in the data directory's Git history slows down much less as workspaces
  accumulate: with 200 workspaces, a commit takes 5.5 ms instead of 18.5 ms.

## Upgrade steps

- If you customized the data directory's own Git repository, commits there now run with `.git` as the current directory
  and work tree. mddb installs no hooks and configures no signing; workspace repositories are unchanged.
  - Make a relative `core.hooksPath` or `user.signingkey` in its `.git/config` absolute. Otherwise Git skips the hooks
    silently, or fails every commit that it must sign.
  - Change any hook that reads or stages work tree files. Git reports every tracked file as deleted there, so a hook
    that runs `git add -u` would commit their deletion.
- If you use an external voice gateway and `server.base_url` is `http://localhost`, the default, add the listening port to
  `issuer` in the gateway's `[[trusted_issuers]]`, such as `http://localhost:8080`. Skip this step with port 80.
- If `server.base_url` is `https://localhost`, or `http://localhost` with the server on port 80, remove the port from the
  redirect URIs that you registered with OAuth providers, such as `http://localhost/auth/google/callback`.

## Documentation updates

- `guide/configuration.md`, `server.http`: with port 0, the system picks a free port and the startup log reports it.
- `guide/voice.md`, external gateway: the issuer is mddb's `server.base_url`, with the listening port when it is
  `http://localhost` and the port is not 80.
- `guide/configuration.md`, `server.base_url`: only an `http://localhost` URL without a port takes the port from `http`,
  and port 80 stays out.
