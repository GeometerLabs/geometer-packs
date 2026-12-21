// Command commerce-explore-adapter exposes Geometer Commerce's real Guard,
// Promo, Cart, Claim, SQLite store, Engine, and ShadowPay packages over the
// geo/2 stdio adapter protocol for state-space exploration, DPOR pruning,
// shrinking, replay, and CI gating.
//
// Modes (-mode):
//
//	promo-arbitrage - Multi-step buy -> partial-cancel -> return(store-credit) -> reorder
//	                  margin-floor & refund/credit mutual-exclusion verification.
//	                  Deliberate negative-test flags:
//	                    -bug=skip-bundle-reprice
//	                    -bug=allow-credit-and-refund
//	                  Optional merchant policy file:
//	                    -config <path/to/config.json>
//	checkout-race   - Concurrent AI checkout sessions racing on the last stock unit &
//	                  capped coupon + support-desk refund timeout retry racing a
//	                  charge.refunded webhook with FaultAlternative (lost-ack) and
//	                  TimerAlternative (reservation TTL expiry).
//	                  Deliberate negative-test flag:
//	                    -bug=skip-claim-lock
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/GeometerLabs/commerce/explore/worlds"
	"github.com/GeometerLabs/monorepo/contracts/go/geoadapter"
)

func main() {
	mode := flag.String("mode", "promo-arbitrage", "exploration world: promo-arbitrage | checkout-race")
	bug := flag.String("bug", "", "optional deliberate negative-test bug: skip-bundle-reprice | allow-credit-and-refund | skip-claim-lock")
	configPath := flag.String("config", "", "optional merchant config.json path (or workspace dir) for promo-arbitrage")
	flag.Parse()

	var (
		world   geoadapter.World
		cleanup func()
	)
	switch *mode {
	case "promo-arbitrage":
		w := worlds.NewPromoArbitrageWorld(worlds.PromoArbitrageConfig{
			Bug:        *bug,
			ConfigPath: *configPath,
		})
		world = w
		cleanup = w.Close
	case "checkout-race":
		w := worlds.NewCheckoutRaceWorld(worlds.CheckoutRaceConfig{
			Bug: *bug,
		})
		world = w
		cleanup = w.Close
	default:
		fmt.Fprintf(os.Stderr, "commerce-explore-adapter: unknown -mode %q (expected promo-arbitrage or checkout-race)\n", *mode)
		os.Exit(2)
	}
	defer cleanup()

	srv := geoadapter.NewServer(world, geoadapter.WithSourceID("commerce-explore-adapter"))
	if err := srv.ServeStdio(); err != nil {
		fmt.Fprintf(os.Stderr, "commerce-explore-adapter error: %v\n", err)
		os.Exit(1)
	}
}
