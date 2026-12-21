// Command markets-explore-adapter exposes Geometer Markets' Order Guard
// state-space worlds over the framed geo/2 stdio adapter protocol.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/GeometerLabs/markets/app/stresscheck"
	"github.com/GeometerLabs/markets/explore"
	"github.com/GeometerLabs/monorepo/contracts/go/geoadapter"
)

func main() {
	mode := flag.String("mode", stresscheck.ModeOrderLifecycle, "state-space mode: order-lifecycle | options-kill-race")
	bug := flag.String("bug", "", "optional negative-test fault variant (e.g. skip-unknown-lock)")
	flag.Parse()

	world, err := explore.NewWorld(*mode, *bug)
	if err != nil {
		fmt.Fprintf(os.Stderr, "markets-explore-adapter: %v\n", err)
		os.Exit(2)
	}
	if closer, ok := world.(interface{ Close() }); ok {
		defer closer.Close()
	}

	srv := geoadapter.NewServer(world, geoadapter.WithSourceID("markets-explore-adapter"))
	if err := srv.ServeStdio(); err != nil {
		fmt.Fprintf(os.Stderr, "markets-explore-adapter: %v\n", err)
		os.Exit(1)
	}
}
