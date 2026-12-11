package analyzer

import (
	"context"
	"errors"
	"runtime"
	"sync/atomic"
	"time"
)

var metrics struct {
	poolWaits, poolWaitNS, queries, queryNS, queryErrors, canceled, rows                   atomic.Int64
	providerRequests, providerInputTokens, providerOutputTokens, jobRetries, peakHeapBytes atomic.Int64
	aiCacheHits, aiLocalAnswers, aiBudgetBlocks, aiCheckpointHits                          atomic.Int64
	aiPromptBlocks, aiRateBlocks, aiEstimatedTokens                                        atomic.Int64
}

var durationBounds = [...]time.Duration{10 * time.Millisecond, 50 * time.Millisecond, 100 * time.Millisecond, 250 * time.Millisecond, time.Second, 5 * time.Second, 15 * time.Second, 60 * time.Second}
var durationBuckets [len(durationBounds) + 1]atomic.Int64

func measureQuery(start time.Time, count int, err error) {
	metrics.queries.Add(1)
	elapsed := time.Since(start)
	metrics.queryNS.Add(elapsed.Nanoseconds())
	bucket := 0
	for bucket < len(durationBounds) && elapsed > durationBounds[bucket] {
		bucket++
	}
	durationBuckets[bucket].Add(1)
	metrics.rows.Add(int64(count))
	if err != nil {
		metrics.queryErrors.Add(1)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		metrics.canceled.Add(1)
	}
}

func sampleMemory() {
	var report runtime.MemStats
	runtime.ReadMemStats(&report)
	for previous := metrics.peakHeapBytes.Load(); int64(report.HeapAlloc) > previous; previous = metrics.peakHeapBytes.Load() {
		if metrics.peakHeapBytes.CompareAndSwap(previous, int64(report.HeapAlloc)) {
			break
		}
	}
}

func metricsSnapshot() record {
	sampleMemory()
	buckets := make(map[string]int64, len(durationBuckets))
	for i, limit := range durationBounds {
		buckets[limit.String()] = durationBuckets[i].Load()
	}
	buckets[">60s"] = durationBuckets[len(durationBounds)].Load()
	return record{
		"pool_waits": metrics.poolWaits.Load(), "pool_wait_ms": metrics.poolWaitNS.Load() / int64(time.Millisecond),
		"report_queries": metrics.queries.Load(), "report_query_ms": metrics.queryNS.Load() / int64(time.Millisecond),
		"report_query_errors": metrics.queryErrors.Load(), "canceled_queries": metrics.canceled.Load(), "rows_returned": metrics.rows.Load(),
		"provider_requests": metrics.providerRequests.Load(), "provider_input_tokens": metrics.providerInputTokens.Load(),
		"provider_output_tokens": metrics.providerOutputTokens.Load(), "job_retries": metrics.jobRetries.Load(),
		"peak_sampled_heap_bytes": metrics.peakHeapBytes.Load(),
		"report_duration_buckets": buckets,
		"ai_cache_hits":           metrics.aiCacheHits.Load(), "ai_local_answers": metrics.aiLocalAnswers.Load(),
		"ai_budget_blocks": metrics.aiBudgetBlocks.Load(), "ai_checkpoint_hits": metrics.aiCheckpointHits.Load(),
		"ai_prompt_blocks": metrics.aiPromptBlocks.Load(), "ai_rate_blocks": metrics.aiRateBlocks.Load(),
		"ai_estimated_input_tokens": metrics.aiEstimatedTokens.Load(),
	}
}
