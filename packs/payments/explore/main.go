// agents-explore-adapter wires Geometer's geo/2 stdio protocol (geo-search +
// geo-replay) directly onto the production Go shop runtimes:
//   - bookings-timer-race  (internal/bookings + internal/runtime + SQLite)
//   - refund-desk-race     (internal/refunddesk + SQLite)
//   - orders-jobs-race     (internal/orders + internal/jobs + SQLite)
package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/GeometerLabs/monorepo/contracts/go/geoadapter"
)

type cleanupWorld interface {
	geoadapter.World
	cleanup()
}

func newWorld(mode, bug string) (cleanupWorld, error) {
	switch mode {
	case "bookings-timer-race":
		if bug != "" && bug != "skip-expiry-recheck" {
			return nil, fmt.Errorf("unknown -bug %q for mode %s (supported: skip-expiry-recheck)", bug, mode)
		}
		return newBookingsWorld(bug), nil
	case "refund-desk-race":
		if bug != "" && bug != "skip-idempotency" {
			return nil, fmt.Errorf("unknown -bug %q for mode %s (supported: skip-idempotency)", bug, mode)
		}
		return newRefundDeskWorld(bug), nil
	case "orders-jobs-race":
		if bug != "" {
			return nil, fmt.Errorf("unknown -bug %q for mode %s", bug, mode)
		}
		return newOrdersJobsWorld(), nil
	default:
		return nil, fmt.Errorf("unknown -mode %q (supported: bookings-timer-race, refund-desk-race, orders-jobs-race)", mode)
	}
}

func run() int {
	mode := flag.String("mode", "bookings-timer-race", "bookings-timer-race | refund-desk-race | orders-jobs-race")
	bug := flag.String("bug", "", "optional negative-test bug injection: skip-expiry-recheck | skip-idempotency")
	flag.Parse()

	w, err := newWorld(*mode, *bug)
	if err != nil {
		fmt.Fprintf(os.Stderr, "agents-explore-adapter: %v\n", err)
		return 2
	}

	var cleanupOnce sync.Once
	doCleanup := func() { cleanupOnce.Do(w.cleanup) }
	defer doCleanup()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	go func() {
		if _, ok := <-sigCh; ok {
			doCleanup()
			os.Exit(130)
		}
	}()

	srv := geoadapter.NewServer(w, geoadapter.WithSourceID("agents-explore-"+*mode))
	if err := srv.ServeStdio(); err != nil {
		fmt.Fprintf(os.Stderr, "agents-explore-adapter: %v\n", err)
		return 1
	}
	return 0
}

func main() {
	os.Exit(run())
}
