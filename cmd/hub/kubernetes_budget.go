package main

import (
	"fmt"
	"os"
	"strconv"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/util/flowcontrol"
)

// Each workload gets one bounded budget shared by its typed and dynamic clients.
// Background reconciliation must never spend a signed control request's tokens.
func kubernetesBudget(base *rest.Config, prefix string, qps float32, burst int) (*rest.Config, error) {
	if raw := os.Getenv(prefix + "_QPS"); raw != "" {
		value, err := strconv.ParseFloat(raw, 32)
		if err != nil || !(value >= 1 && value <= 200) {
			return nil, fmt.Errorf("%s_QPS must be between 1 and 200", prefix)
		}
		qps = float32(value)
	}
	if raw := os.Getenv(prefix + "_BURST"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > 400 {
			return nil, fmt.Errorf("%s_BURST must be between 1 and 400", prefix)
		}
		burst = value
	}
	cfg := rest.CopyConfig(base)
	cfg.QPS, cfg.Burst = qps, burst
	cfg.RateLimiter = flowcontrol.NewTokenBucketRateLimiter(qps, burst)
	return cfg, nil
}
