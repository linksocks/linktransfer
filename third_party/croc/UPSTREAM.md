# Croc source

This directory contains the Croc packages used by Linktransfer, based on `github.com/linksocks/croc` tag `v1.1.1` (commit `22c41e33`). Unused CLI and installer packages are not included.

The source is kept inside the Linktransfer module so published Go module builds, release binaries, CI, and Docker builds all use the same patched transfer implementation. Internal Croc imports use the Linktransfer module path.

The upstream license is included in `LICENSE`.