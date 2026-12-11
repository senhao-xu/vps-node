package agentruntime

import (
	"context"
	"fmt"
	"sync"
	"testing"
)

func TestBRDebugRun(t *testing.T) {
	d := NewBackRouteDetector()
	ctx := context.Background()
	probes := make([]backRouteCarrierProbe, len(backRouteCities)*len(backRouteCarriers))
	var wg sync.WaitGroup
	for ci, city := range backRouteCities {
		targets := backRouteTargets[city]
		for k, carrier := range backRouteCarriers {
			idx := ci*len(backRouteCarriers) + k
			probes[idx] = backRouteCarrierProbe{cityIndex: ci, carrier: carrier}
			wg.Add(1)
			go func(idx int, carrier string, ips []string) {
				defer wg.Done()
				hops, clean, err := d.probe(ctx, ips)
				probes[idx].hops, probes[idx].clean, probes[idx].err = hops, clean, err
			}(idx, carrier, targets[carrier])
		}
	}
	wg.Wait()
	d.fillASNs(ctx, probes)
	for _, p := range probes {
		city := backRouteCities[p.cityIndex]
		line := "n/a"
		if p.clean && len(p.hops) > 0 {
			switch p.carrier {
			case "telecom":
				line = detectTelecomLine(p.hops)
			case "unicom":
				line = detectUnicomLine(p.hops)
			case "mobile":
				line = detectMobileLine(p.hops)
			}
		} else if p.clean {
			line = backRouteLineHidden
		} else {
			line = backRouteLineFailed
		}
		fmt.Printf("== %s/%s clean=%v hops=%d => %s\n", city, p.carrier, p.clean, len(p.hops), line)
	}
}
