package probe

// TCPPing, DNS and Curl measure each target separately, one ping after the
// other, as SmokePing's "forking" probes do. They differ only in the
// settings of a target and in the way one ping is measured. Therefore, they
// share the code in this file.

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// perTargetPinger is a probe type that measures each target separately.
// TargetSettings is the type of a target's settings after they are checked.
type perTargetPinger[TargetSettings any] struct {
	description TypeDescription
	// method is the way a ping is measured, such as "TCP connect". The note
	// of each round begins with it.
	method string
	// parseTargetSettings reads and checks the settings of one target. They
	// are the settings of its probe, except where the target has values of
	// its own.
	parseTargetSettings func(settings Settings) (TargetSettings, error)
	// ping measures one ping to a host. It returns the round-trip time and
	// the address that was measured. The address is host:port for TCPPing
	// and DNS or a URL for Curl. It is empty when TCPPing could not resolve
	// the host, DNS could not resolve the server or Curl could not resolve
	// GatewayHost. Curl returns the URL even when the request failed. The
	// error is the reason why the ping was lost. addresses is the cache
	// through which each host is resolved only once per round.
	ping func(ctx context.Context, addresses *resolveCache, host string, settings TargetSettings) (time.Duration, string, error)
}

// perTargetSettings returns the settings that all per-target probe types
// have. Only the default timeout differs between them.
func perTargetSettings(defaultTimeoutSeconds string) []SettingDescription {
	return []SettingDescription{
		{Name: "timeout", SettableOnTarget: true, DefaultValue: defaultTimeoutSeconds, Unit: "seconds", Meaning: "seconds to wait for one ping before counting it as lost"},
		{Name: "hostinterval", SettableOnTarget: true, DefaultValue: "0.5", Unit: "seconds", Meaning: "seconds between the starts of consecutive pings to the same target"},
		{Name: "forks", DefaultValue: "5", Meaning: "number of targets measured in parallel"},
	}
}

// probeType returns the pinger as an entry of the table of probe types.
func (pinger perTargetPinger[TargetSettings]) probeType() probeType {
	return probeType{description: pinger.description, build: pinger.buildProber}
}

// perTargetProber measures the rounds of one probe of a per-target type.
type perTargetProber[TargetSettings any] struct {
	pinger perTargetPinger[TargetSettings]
	// parallelTargets is the number of targets that are measured at once,
	// from the forks setting.
	parallelTargets int
	targets         []pingedTarget[TargetSettings]
}

// pingedTarget is one target of a per-target probe, with its settings
// checked.
type pingedTarget[TargetSettings any] struct {
	identifier   string
	host         string
	hostInterval time.Duration
	settings     TargetSettings
}

// buildProber returns the probe's prober after it checks the values of the
// settings of the probe and of its targets.
func (pinger perTargetPinger[TargetSettings]) buildProber(probeSettings Settings, targets []Target) (roundMeasurer, error) {
	parallelTargets, err := probeSettings.integer("forks", 5, 1, 1000)
	if err != nil {
		return nil, err
	}
	// The values of the probe section are checked separately, before those
	// of any target. This way, wrong values in the probe section are found
	// even when the probe does not have any targets. Such errors are
	// reported at the probe section instead of at the first target.
	_, _, err = pinger.readTargetSettings(probeSettings)
	if err != nil {
		return nil, err
	}
	prober := &perTargetProber[TargetSettings]{pinger: pinger, parallelTargets: parallelTargets}
	for _, target := range targets {
		hostInterval, targetSettings, err := pinger.readTargetSettings(probeSettings.overlaidWith(target.Settings))
		if err != nil {
			return nil, forTarget(target.Identifier, err)
		}
		pinged := pingedTarget[TargetSettings]{
			identifier:   target.Identifier,
			host:         target.Host,
			hostInterval: hostInterval,
			settings:     targetSettings,
		}
		prober.targets = append(prober.targets, pinged)
	}
	return prober, nil
}

// readTargetSettings reads the settings of one target. It returns
// hostinterval together with the settings that parseTargetSettings reads
// for the target's probe type. All per-target probe types have
// hostinterval.
func (pinger perTargetPinger[TargetSettings]) readTargetSettings(settings Settings) (time.Duration, TargetSettings, error) {
	var noSettings TargetSettings
	hostInterval, err := settings.seconds("hostinterval", 0.5, 0, 3600)
	if err != nil {
		return 0, noSettings, err
	}
	targetSettings, err := pinger.parseTargetSettings(settings)
	if err != nil {
		return 0, noSettings, err
	}
	return hostInterval, targetSettings, nil
}

// measureRound measures pingsPerTarget pings to each target. At most
// parallelTargets targets are measured at the same time.
func (prober *perTargetProber[TargetSettings]) measureRound(ctx context.Context, pingsPerTarget int) ([]TargetRoundResult, []string) {
	results := make([]TargetRoundResult, len(prober.targets))
	addresses := newResolveCache()
	// measurementSlots contains one value for each target that is being
	// measured. The goroutine of a target waits for a free slot before it
	// starts.
	measurementSlots := make(chan struct{}, prober.parallelTargets)
	var waitGroup sync.WaitGroup
	for targetIndex, target := range prober.targets {
		waitGroup.Add(1)
		go func(targetIndex int, target pingedTarget[TargetSettings]) {
			defer waitGroup.Done()
			measurementSlots <- struct{}{}
			defer func() {
				<-measurementSlots
			}()
			results[targetIndex] = prober.measureTarget(ctx, addresses, target, pingsPerTarget)
		}(targetIndex, target)
	}
	waitGroup.Wait()
	note := fmt.Sprintf("%s, at most %d targets in parallel", prober.pinger.method, prober.parallelTargets)
	if prober.parallelTargets == 1 {
		note = prober.pinger.method + ", one target at a time"
	}
	return results, []string{note}
}

// measureTarget measures pingsPerTarget pings to one target, one after the
// other, each hostinterval after the start of the one before.
func (prober *perTargetProber[TargetSettings]) measureTarget(ctx context.Context, addresses *resolveCache,
	target pingedTarget[TargetSettings], pingsPerTarget int) TargetRoundResult {
	result := TargetRoundResult{
		TargetIdentifier:      target.identifier,
		RoundTripTimesSeconds: lostRoundTripTimes(pingsPerTarget),
	}
	var lastError error
	failureCount := 0
	for pingIndex := 0; pingIndex < pingsPerTarget; pingIndex++ {
		startedAt := time.Now()
		roundTripTime, probedAddress, err := prober.pinger.ping(ctx, addresses, target.host, target.settings)
		if probedAddress != "" {
			result.ProbedAddress = probedAddress
		}
		if err != nil {
			lastError = err
			failureCount++
		} else {
			result.RoundTripTimesSeconds[pingIndex] = roundTripTime.Seconds()
		}
		isLastPing := pingIndex == pingsPerTarget-1
		if isLastPing {
			break
		}
		if !sleepOrCancel(ctx, time.Until(startedAt.Add(target.hostInterval))) {
			result.ErrorMessage = "round canceled: " + ctx.Err().Error()
			return result
		}
	}
	if failureCount == 0 {
		return result
	}
	if pingsPerTarget == 1 {
		result.ErrorMessage = fmt.Sprintf("the ping failed: %v", lastError)
		return result
	}
	result.ErrorMessage = fmt.Sprintf("%d of %d pings failed (last error: %v)", failureCount, pingsPerTarget, lastError)
	return result
}
