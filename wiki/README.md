# Wiki source

These files are the reviewed source of the
[GitHub Wiki](https://github.com/pillars-infra/among-clusters/wiki).
`.github/workflows/wiki-sync.yml` mirrors this directory into the Wiki on every
push to `main`, so edit pages here through a pull request; direct Wiki edits are
overwritten by the next sync. `amocls.org/wiki/` is rebuilt from the Wiki.

File names are page names (`Home.md`, `_Sidebar.md`, `Page-name.md`). Link
between pages by page name, for example `[Install](Installation-and-configuration)`.

Until the first Wiki page is saved on GitHub (which creates the Wiki
repository), the sync job reports a warning and `amocls.org/wiki/` renders this
directory directly.
