package model

import (
	"testing"
	"time"
)

func TestTokenRoutingObservationRequiresThreeSuccessfulObservedSamples(t *testing.T) {
	const modelName = "custom-route-observation-test"
	const streamID = 987654321
	now := time.Now()
	RecordTokenRoutingObservation(streamID, modelName, TokenRoutingObservation{Stream: true, Success: false, FirstWait: time.Millisecond, OutputTokensPerSecond: 1000})
	if _, ok := TokenRoutingExperience(streamID, modelName, TokenRouteLatency, true, now); ok {
		t.Fatal("failure must not supply latency measurement")
	}
	if _, ok := TokenRoutingExperience(streamID, modelName, TokenRouteThroughput, true, now); ok {
		t.Fatal("failure must not supply throughput measurement")
	}
	for i := 0; i < 2; i++ {
		RecordTokenRoutingObservation(streamID, modelName, TokenRoutingObservation{Stream: true, Success: true, FirstWait: time.Second, OutputTokensPerSecond: 10})
	}
	if _, ok := TokenRoutingExperience(streamID, modelName, TokenRouteLatency, true, now); ok {
		t.Fatal("two valid observations are still cold")
	}
	if _, ok := TokenRoutingExperience(streamID, modelName, TokenRouteThroughput, true, now); ok {
		t.Fatal("two valid observations are still cold")
	}
	RecordTokenRoutingObservation(streamID, modelName, TokenRoutingObservation{Stream: true, Success: true, FirstWait: 0, OutputTokensPerSecond: 0})
	if _, ok := TokenRoutingExperience(streamID, modelName, TokenRouteLatency, true, now); ok {
		t.Fatal("zero first wait is not an observation")
	}
	if _, ok := TokenRoutingExperience(streamID, modelName, TokenRouteThroughput, true, now); ok {
		t.Fatal("zero throughput is not an observation")
	}
	RecordTokenRoutingObservation(streamID, modelName, TokenRoutingObservation{Stream: true, Success: true, FirstWait: 2 * time.Second, OutputTokensPerSecond: 20})
	latency, ok := TokenRoutingExperience(streamID, modelName, TokenRouteLatency, true, now)
	if !ok || latency <= 0 {
		t.Fatalf("three observed successful latencies should compare: score=%v available=%v", latency, ok)
	}
	throughput, ok := TokenRoutingExperience(streamID, modelName, TokenRouteThroughput, true, now)
	if !ok || throughput != 10 {
		t.Fatalf("throughput median should use positive successful samples: score=%v available=%v", throughput, ok)
	}
}
