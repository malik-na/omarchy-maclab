//go:build labengine

package labtest

import _ "embed"

// engine.tar.gz is the test tool's tarball as release/build.sh made it,
// put here only for the build of a release's lab-linux-arm64 (Makefile,
// release-binaries) and never kept in the tree.
//
//go:embed engine.tar.gz
var embedded []byte

func init() { Engine = embedded }
